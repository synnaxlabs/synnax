// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, resource, Synnax as Client } from "@synnaxlabs/client";
import { Color, Synnax } from "@synnaxlabs/pluto";
import { color, compare, math, type TimeRange, TimeSpan } from "@synnaxlabs/x";
import pluralize from "pluralize";

import type { Retention } from "@/platform/retention";
import { SavedData } from "@/platform/saved-data";
import { Session } from "@/session";

/** Something that uses the disk, with the size of what it holds. */
export interface Item {
  key: string;
  /** Absent for what can have no rule, such as timestamps. */
  id?: resource.ID;
  name: string;
  /** In bytes. */
  size: number;
  /** Every channel inside. */
  channels: channel.Key[];
  /** The largest first. */
  children: Item[];
}

/** An item at the top of the list, with its color on the whole page. */
export interface Top extends Item {
  color: string;
  /**
   * What to multiply the sizes that the Core gives for its channels by. Less than 1
   * when it shares timestamps with other items, which count in full for each.
   */
  scale: number;
}

/** What fills the disk. The sizes are in bytes. */
export interface Disk {
  /** The largest first. */
  tops: Top[];
  /** The size of the saved data. */
  total: number;
  /** Deleted samples that still wait for their space. */
  deleted: number;
  /** The time from the first saved sample to the last. */
  stored?: TimeRange;
  /** Absent for a Core with no disk to fill. */
  space?: Space;
}

export interface Space {
  size: number;
  free: number;
  /** What the saved data can still take before the Core stops saving. */
  room: number;
  /** Files that hold no saved data. */
  other: number;
}

/** The deleted samples, as one more item on the page. */
export const DELETED = {
  key: "deleted",
  name: "Deleted data, space not free yet",
  color: "var(--pluto-gray-l7)",
};

const SMALLER_COLOR = "var(--pluto-gray-l9)";

/** Each item at the top is one color, and one more question to the Core. */
const MOST_TOPS = 16;

// Sizes that look the same on the page go by name, so that they do not trade places
// with each sample.
const LARGEST_FIRST = (a: Item, b: Item): number =>
  Number(b.size.toPrecision(2)) - Number(a.size.toPrecision(2)) ||
  compare.natural(a.name, b.name);

const createItems = (
  { nodes }: Retention.Tree,
  { channels }: framer.DiskUsage,
): Item[] => {
  const sizes = new Map(channels.map(({ key, size }) => [String(key), size.valueOf()]));
  const inside = Map.groupBy(nodes, ([, { parent }]) =>
    nodes.has(parent) ? parent : "",
  );
  const itemsIn = (key: string): Item[] =>
    (inside.get(key) ?? [])
      .map(([child]) => createItem(child))
      .filter(({ channels }) => channels.length > 0)
      .sort(LARGEST_FIRST);
  const createItem = (key: string): Item => {
    const { id, name } = nodes.get(key)!;
    if (id.type === "channel") {
      const size = sizes.get(id.key);
      // The Core leaves out a channel whose samples the user cannot read.
      const channels = size == null ? [] : [Number(id.key)];
      return { key, id, name, size: size ?? 0, channels, children: [] };
    }
    const children = itemsIn(key);
    return {
      key,
      id,
      name,
      size: math.sum(children.map(({ size }) => size)),
      channels: children.flatMap(({ channels }) => channels),
      children,
    };
  };
  return itemsIn("");
};

const holdsData = ({ size }: Item): boolean => size > 0;

const nameSmaller = (items: Item[]): string => {
  const types = new Set(items.map(({ id }) => id?.type));
  let what = "item";
  if (types.size === 1)
    if (types.has("group")) what = "folder";
    else if (types.has("channel")) what = "channel";
  return `${items.length.toLocaleString()} smaller ${pluralize(what, items.length)}`;
};

/** @returns the largest items at the top of the tree, with the smaller ones as one. */
const topsOf = (tree: Retention.Tree, usage: framer.DiskUsage): Item[] => {
  let items = createItems(tree, usage).filter(holdsData);
  // A project tells nothing until there is another one.
  if (items.length === 1 && items[0].id?.type === "project")
    items = items[0].children.filter(holdsData);
  if (items.length <= MOST_TOPS) return items;
  const smaller = items.slice(MOST_TOPS);
  return [
    ...items.slice(0, MOST_TOPS),
    {
      key: "smaller",
      name: nameSmaller(smaller),
      size: math.sum(smaller.map(({ size }) => size)),
      channels: smaller.flatMap(({ channels }) => channels),
      children: smaller,
    },
  ];
};

/** Adds the timestamps that the Core stores for the item and that no channel holds. */
const addTimestamps = (item: Item, size: number): Item => {
  if (size === 0) return item;
  const sized = { ...item, size: item.size + size };
  if (item.children.length === 0) return sized;
  const timestamps: Item = {
    key: `${item.key} timestamps`,
    name: "Timestamps",
    size,
    channels: [],
    children: [],
  };
  return { ...sized, children: [...item.children, timestamps].sort(LARGEST_FIRST) };
};

interface Sizes {
  usage: framer.DiskUsage;
  /**
   * The size of the timestamps of each item at the top, by its key. Timestamps that
   * items share count in full for each.
   */
  timestamps: ReadonlyMap<string, number>;
}

const loadSizes = async (client: Client, tree: Retention.Tree): Promise<Sizes> => {
  const usage = await client.diskUsage();
  const timestamps = await Promise.all(
    topsOf(tree, usage).map(async ({ key, channels }) => {
      const { clocks } = await client.diskUsage(channels);
      return [key, clocks.size.valueOf()] as const;
    }),
  );
  return { usage, timestamps: new Map(timestamps) };
};

const createDisk = (
  tree: Retention.Tree,
  { usage, timestamps }: Sizes,
  colors: color.Color[],
): Disk => {
  const counted = math.sum(timestamps.values());
  const clocks = usage.clocks.size.valueOf();
  // The items split what they share, so that they add up to the total.
  const split = counted > clocks ? clocks / counted : 1;
  // The smaller items go last, also when they are large together.
  const items = topsOf(tree, usage)
    .map((item) => {
      const inside = timestamps.get(item.key) ?? 0;
      const sized = addTimestamps(item, inside * split);
      return { ...sized, scale: sized.size / (item.size + inside) };
    })
    .sort((a, b) => Number(a.id == null) - Number(b.id == null) || LARGEST_FIRST(a, b));
  // An item keeps its color when it outgrows another one.
  const keys = items.flatMap(({ key, id }) => (id == null ? [] : [key])).sort();
  const colorOf = ({ key, id }: Item): string =>
    id == null || colors.length === 0
      ? SMALLER_COLOR
      : color.hex(colors[keys.indexOf(key) % colors.length]);
  const all = [...usage.channels, usage.clocks];
  const total = math.sum(all.map(({ size }) => size.valueOf()));
  const deleted = math.sum(all.map(({ deleted }) => deleted.valueOf()));
  const disk: Disk = {
    tops: items.map((item) => ({ ...item, color: colorOf(item) })),
    total,
    deleted,
    stored: SavedData.storedIn(usage),
  };
  if (usage.disk == null) return disk;
  const [size, free, reserve] = [
    usage.disk.size.valueOf(),
    usage.disk.free.valueOf(),
    usage.disk.reserve.valueOf(),
  ];
  disk.space = {
    size,
    free,
    room: Math.max(0, free - reserve),
    other: Math.max(0, size - free - total - deleted),
  };
  return disk;
};

// With 10,000 channels, each time takes the Core about a second of work.
const REFRESH = TimeSpan.seconds(30);

export interface DiskResult {
  /** Absent until it loads. A later read that fails does not take it away. */
  disk?: Disk;
  usage?: framer.DiskUsage;
  /** Why the last read failed. */
  error?: Error;
  retry: () => void;
}

/** Reads what fills the disk, again and again while the page shows. */
export const useDisk = (tree?: Retention.Tree): DiskResult => {
  const client = Synnax.use();
  const colors = Color.useSeriesValues();
  const visible = Session.Panel.useSelectIsSurfaceVisible();
  const { last, error, retry } = SavedData.useLoaded(
    client == null || tree == null ? null : tree.shape,
    async () => await loadSizes(client!, tree!),
    { refresh: visible ? REFRESH : undefined },
  );
  if (tree == null || last == null) return { error, retry };
  return { disk: createDisk(tree, last, colors), usage: last.usage, error, retry };
};

/** The bars of the chart, with the part of each item by its key. */
export interface Stack {
  view: SavedData.View;
  step: SavedData.Step;
  bars: SavedData.Bar[];
}

/** Loads how much each item saved in each step of the time. */
export const loadStack = async (
  client: Client,
  tops: Top[],
  view: SavedData.View,
  width: number,
): Promise<Stack> => {
  const loaded = await Promise.all(
    tops.map(
      async ({ channels }) =>
        await SavedData.loadBars(client, channels, view, width, []),
    ),
  );
  const [{ step, bars }] = loaded;
  return {
    view,
    step,
    bars: bars.map((bar, i) => {
      const sizes = loaded.map(({ bars }, j) => bars[i].size * tops[j].scale);
      return {
        ...bar,
        size: math.sum(sizes),
        parts: new Map(tops.map(({ key }, j) => [key, sizes[j]])),
      };
    }),
  };
};
