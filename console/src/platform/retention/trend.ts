// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, Synnax as Client } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Synnax } from "@synnaxlabs/pluto";
import {
  compare,
  math,
  type Size,
  TimeRange,
  TimeSpan,
  TimeStamp,
  unique,
} from "@synnaxlabs/x";
import pluralize from "pluralize";

import {
  type Draft,
  draftOf,
  type Exception,
  hash,
  inside,
  longerIn,
  split,
} from "@/platform/retention/rule";
import { ruleOf, type Tree } from "@/platform/retention/tree";
import { SavedData } from "@/platform/saved-data";

const DAY = Number(TimeSpan.DAY.valueOf());

/** The days of new data that the rates come from. */
const RECENT_DAYS = 30;
/** With less than this, one long test would stand for a whole month. */
const MIN_DAYS = 7;
/** The days from now at which to work out the size, and then for good. */
const DAYS = [1, 2, 3, 5, 7, 10, 14, 21, 30, 45, 60, 90, 120, 180, 270, 365];
/** The share of the new data that can stay forever and still not fill the disk. */
const NEGLIGIBLE = 0.02;

/** What the rules make of the size of the saved data, when new data comes as before. */
export interface Trend {
  /** The age of the oldest data, in days. */
  days: number;
  /** The bytes of new data in a day, without the data that is too new for a rate. */
  growth: number;
  /** The part of the growth that rules delete later. */
  removed: number;
  /** Whether the growth leaves out channels with less than a day of data. */
  partial: boolean;
  /** Whether rules already delete data, or do within a day. */
  removing: boolean;
  /** The bytes that the data grows by until each of {@link DAYS}. */
  net: number[];
  /** The bytes that the data grows by in the end. Infinity when it never stops. */
  final: number;
}

const KEEP_ALL: Draft = { exceptions: [] };

/** @returns the time in days, where an absent one is forever. */
const daysOf = (keep?: TimeSpan): number => keep?.days ?? Infinity;

const LONGEST_FIRST = compare.reverse(
  compare.by<Pick<Exception, "keep">, number>(
    ({ keep }) => daysOf(keep),
    compare.numbers,
  ),
);

/** The channels with one rule, or with rules that keep the same. */
interface Flow {
  draft: Draft;
  channels: channel.Key[];
  stored: SavedData.View;
}

const flowsOf = (tree: Tree, { channels }: framer.DiskUsage): Flow[] => {
  const flows = new Map<string, Flow>();
  channels.forEach(({ key, stored }) => {
    if (stored == null) return;
    const { start, end } = SavedData.viewOf(stored);
    const rule = ruleOf(tree, { type: "channel", key: key.toString() })?.rule;
    const draft = rule == null ? KEEP_ALL : draftOf(rule);
    const id = hash(draft);
    const flow = flows.get(id);
    if (flow == null) {
      flows.set(id, { draft, channels: [key], stored: { start, end } });
      return;
    }
    flow.channels.push(key);
    flow.stored.start = Math.min(flow.stored.start, start);
    flow.stored.end = Math.max(flow.stored.end, end);
  });
  // Flows that tie in a range stay in this order there, so most rules need one order.
  return [...flows.values()].sort((a, b) => LONGEST_FIRST(a.draft, b.draft));
};

/** @returns how long the rule keeps data, then how long each exception does. */
const keepsOf = (draft: Draft): Array<Pick<Exception, "id" | "keep">> => [
  { id: "goes", keep: draft.keep },
  ...longerIn(draft),
];

const ALL_TIME = SavedData.viewOf(TimeRange.MAX);

/** The flows from the one that keeps its data longest. */
interface Order {
  flows: Flow[];
  /** The times when the flows have another order. */
  except: SavedData.View[];
}

/** An exception can put a flow before another in some ranges only. */
const ordersOf = (flows: Flow[], ranges: SavedData.LabeledRange[]): Order[] => {
  const kept = flows.map((flow) => {
    const keeps = new Map(keepsOf(flow.draft).map(({ id, keep }) => [id, keep]));
    const exceptions = longerIn(flow.draft).map(({ id, ranges }) => ({ id, ranges }));
    const draft = { keep: TimeSpan.ZERO, exceptions };
    return { flow, keeps, pieces: split(draft, ALL_TIME.end, ALL_TIME, ranges) };
  });
  const starts = unique
    .unique(kept.flatMap(({ pieces }) => pieces.map(({ start }) => start)))
    .sort(compare.numbers);
  const orders = new Map<string, { flows: Flow[]; views: SavedData.View[] }>();
  starts.forEach((start, i) => {
    const view = { start, end: starts[i + 1] ?? ALL_TIME.end };
    const sorted = kept
      .map(({ flow, keeps, pieces }) => ({
        flow,
        keep: keeps.get(inside(pieces, view)[0].kind),
      }))
      .sort(LONGEST_FIRST)
      .map(({ flow }) => flow);
    const id = sorted.map((flow) => flows.indexOf(flow)).join();
    const order = orders.get(id);
    if (order == null) orders.set(id, { flows: sorted, views: [view] });
    else order.views.push(view);
  });
  return [...orders.values()].map(({ flows, views }) => ({
    flows,
    except: SavedData.without([ALL_TIME], views),
  }));
};

/** New data that stays for some days. */
interface Rate {
  /** The bytes in a day. */
  size: number;
  keep: number;
  /** Whether the data is old enough to tell what a day adds. */
  known: boolean;
}

interface FlowTrend {
  rates: Rate[];
  /** The bytes of old data that are gone by each of {@link DAYS}, and in the end. */
  gone: number[];
}

/**
 * Measures what the channels add to those that keep their data longer. The Core keeps
 * the timestamps that channels share until the last one lets go of them.
 */
const loadSizes = async (
  client: Client,
  channels: channel.Key[],
  longer: channel.Key[],
  times: TimeRange[],
): Promise<number[]> => {
  if (times.length === 0) return [];
  const [all, before] = await Promise.all([
    client.diskUsage([...longer, ...channels], times),
    client.diskUsage(longer, times),
  ]);
  return all.timeRanges.map((size, i) => size.sub(before.timeRanges[i]).valueOf());
};

const loadFlow = async (
  client: Client,
  { draft, channels, stored }: Flow,
  longer: channel.Key[],
  except: SavedData.View[],
  ranges: SavedData.LabeledRange[],
  now: number,
): Promise<FlowTrend> => {
  const saved = (now - stored.start) / DAY;
  const age = Math.min(Math.max(saved, 1), RECENT_DAYS);
  // New data stays as long as the exception that takes it does, or else as the rule.
  const exceptions = longerIn(draft);
  const recent = split(
    { keep: TimeSpan.ZERO, exceptions },
    now,
    { start: now - age * DAY, end: now },
    ranges,
  );
  const fresh = keepsOf(draft).map(({ id, keep }) => {
    const days = Math.min(age, daysOf(keep));
    const window = { start: now - days * DAY, end: now };
    return {
      days,
      keep: daysOf(keep),
      views: inside(recent, window).filter(({ kind }) => kind === id),
    };
  });
  // Each step takes what the ones before it left.
  const longest = Math.max(
    0,
    ...[draft.keep, ...exceptions.map(({ keep }) => keep)]
      .map(daysOf)
      .filter(Number.isFinite),
  );
  const ever = Math.max(now + DAYS.at(-1)! * DAY, stored.end + longest * DAY);
  let taken: SavedData.View[] = [];
  const old = [...DAYS.map((days) => now + days * DAY), ever].map((at) => {
    const goes = split(draft, at, stored, ranges).filter(({ kind }) => kind === "goes");
    const views = SavedData.without(goes, taken);
    taken = goes;
    return views;
  });
  const views = [...fresh.map(({ views }) => views), ...old].map((views) =>
    SavedData.without(views, except),
  );
  const measured = await loadSizes(
    client,
    channels,
    longer,
    views.flat().map(SavedData.toTimeRange),
  );
  let next = 0;
  const sizes = views.map(({ length }) => {
    const from = next;
    next += length;
    return math.sum(measured.slice(from, next));
  });
  let gone = 0;
  return {
    rates: fresh.map(({ days, keep }, i) => ({
      size: sizes[i] / days,
      keep,
      // A rule that keeps less than a day never leaves a day of data. After it deletes,
      // the oldest sample is a little newer than the time that it keeps.
      known: saved >= Math.min(1, keep * 0.9),
    })),
    gone: sizes.slice(fresh.length).map((size) => (gone += size)),
  };
};

const sizeOf = (rates: Rate[]): number => math.sum(rates.map(({ size }) => size));

const loadTrend = async (
  client: Client,
  tree: Tree,
  usage: framer.DiskUsage,
  ranges: SavedData.LabeledRange[],
  now: TimeStamp,
): Promise<Trend> => {
  const at = Number(now.valueOf());
  const flows = flowsOf(tree, usage);
  const loaded = await Promise.all(
    ordersOf(flows, ranges).flatMap(({ flows, except }) =>
      flows.map(async (flow, i) => {
        const longer = flows.slice(0, i).flatMap(({ channels }) => channels);
        return await loadFlow(client, flow, longer, except, ranges, at);
      }),
    ),
  );
  const rates = loaded.flatMap(({ rates }) => rates);
  const limited = rates.filter(({ keep }) => Number.isFinite(keep));
  const total = sizeOf(rates);
  const known = rates.filter(({ known }) => known);
  const goneBy = (step: number): number =>
    math.sum(loaded.map(({ gone }) => gone[step]));
  return {
    days: (at - Math.min(at, ...flows.map(({ stored }) => stored.start))) / DAY,
    growth: sizeOf(known),
    removed: sizeOf(known.filter(({ keep }) => Number.isFinite(keep))),
    partial: rates.some(({ known, size }) => !known && size > 0),
    removing: goneBy(0) > 0,
    net: DAYS.map(
      (days, i) =>
        math.sum(rates.map(({ size, keep }) => size * Math.min(days, keep))) -
        goneBy(i),
    ),
    final:
      total - sizeOf(limited) > total * NEGLIGIBLE
        ? Infinity
        : math.sum(limited.map(({ size, keep }) => size * keep)) - goneBy(DAYS.length),
  };
};

// The rates come from days of data, so they change slowly.
const REFRESH = TimeSpan.minutes(5);

export interface TrendResult {
  /** Absent until it loads. */
  trend?: Trend;
  error?: Error;
}

/** Works out how the size of the saved data goes on from the data of the last days. */
export const useTrend = (tree?: Tree, usage?: framer.DiskUsage): TrendResult => {
  const client = Synnax.use();
  const now = useNow((now) => now.add(REFRESH));
  const rules = [...(tree?.rules.values() ?? [])];
  const stored = usage == null ? undefined : SavedData.storedIn(usage);
  const excepts = rules.some(({ keepLonger }) => keepLonger.length > 0);
  // With no end, the query stays the same while the newest data comes in.
  const { ranges, error } = SavedData.useRangesIn(
    stored == null || !excepts ? undefined : new TimeRange(stored.start, TimeStamp.MAX),
  );
  const ready = client != null && usage != null && (ranges != null || !excepts);
  const key = [
    now.toString(),
    tree?.shape,
    ...rules.map((rule) => `${rule.key} ${hash(draftOf(rule))}`),
    SavedData.hashRanges(ranges ?? []),
  ].join();
  const loaded = SavedData.useLoaded(
    ready && tree != null ? key : null,
    async () => await loadTrend(client!, tree!, usage!, ranges ?? [], now),
  );
  return { trend: loaded.value, error: error ?? loaded.error };
};

/** @returns the days until the data takes the room, or undefined for over a year. */
const daysUntil = ({ net }: Trend, room: number): number | undefined => {
  let [day, size] = [0, 0];
  for (let i = 0; i < net.length; i++) {
    if (net[i] >= room && net[i] > size)
      return day + ((DAYS[i] - day) * Math.max(0, room - size)) / (net[i] - size);
    [day, size] = [DAYS[i], net[i]];
  }
  return undefined;
};

const WEEK = 7;
const MONTH = 30.4;

const nameDays = (days: number): string => {
  if (days >= 60) return pluralize("month", Math.round(days / MONTH), true);
  if (days >= 14) return pluralize("week", Math.round(days / WEEK), true);
  return pluralize("day", Math.max(1, Math.round(days)), true);
};

/** Says when the saved data fills the room on the disk, as loosely as it is known. */
export const nameFill = (trend: Trend, room: Size): string => {
  if (trend.days < MIN_DAYS) return "Not enough data yet for a forecast";
  const days = daysUntil(trend, room.valueOf());
  if (days != null) return `Full in about ${nameDays(days)}`;
  return trend.final < room.valueOf() ? "Not filling up" : "Full in more than a year";
};

/** Says how much new data comes in a day, and how much of it rules delete. */
export const nameGrowth = (trend: Trend): string => {
  const { days, growth, removed, partial, removing } = trend;
  if (Math.round(growth) === 0) {
    if (partial)
      return `The ${days < 1 ? "saved" : "new"} data covers less than a day.`;
    return `No new data in the last ${pluralize("day", RECENT_DAYS, true)}.`;
  }
  const parts = [`About ${SavedData.nameSize(growth)} of new data a day.`];
  if (Math.round(removed) !== 0) {
    const verb = removing ? "delete" : "will delete";
    parts.push(`Retention rules ${verb} ${SavedData.nameSize(removed)} a day.`);
  }
  if (partial) parts.push("Channels with less than a day of data do not count.");
  return parts.join(" ");
};
