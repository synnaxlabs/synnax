// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  arc,
  type calculation,
  channel,
  type connection,
  type rack,
  type resource,
  task,
} from "@synnaxlabs/client";
import { compare, map } from "@synnaxlabs/x";

import type { Reports } from "@/vis/problem/reports";

/** Kind is what sort of problem a cause is, which picks its icon. */
export type Kind = "stale" | "missing" | "failed" | "setup" | "unset";

/** Part is a part of a view that a cause touches: a symbol, a line, or a cell. */
export interface Part {
  key: string;
  /** The name that shows for it, or else the name of its channel. */
  name: string;
  /** How its channel leads to the cause, when another channel is in between. */
  via?: string;
  /** Parts that count as one share it, as the lines of a pipe do. */
  group?: string;
}

/** Cause is one reason why parts have no good data. */
export interface Cause {
  /** Two causes with one key are the same cause. */
  key: string;
  kind: Kind;
  /** The name of what failed, such as a task. Absent when it is not known. */
  source?: string;
  message: string;
  description: string;
  /** The record to open to fix it. */
  opens?: resource.ID;
  parts: Part[];
}

/** @returns how many parts the cause touches. The parts of one group count as one. */
export const countParts = ({ parts }: Pick<Cause, "parts">): number =>
  new Set(parts.map(({ key, group }) => group ?? key)).size;

type Task = Pick<task.Task, "key" | "name" | "rack" | "configHash" | "status">;
type Calculation = Pick<calculation.Calculation, "key" | "output" | "reads" | "status">;
type Rack = Pick<rack.Rack, "key" | "name" | "status">;
type Channel = Pick<channel.Channel, "key" | "handle" | "name" | "uses">;

/** Records is what the Core knows of the channels in the reports. */
export interface Records {
  connection: Pick<connection.Status, "variant" | "message" | "description">;
  /** The channels in the reports, and those that their calculations read. */
  channels: Channel[];
  /** The calculations that write the channels in the reports. */
  calculations: Calculation[];
  /** The tasks that write the channels. */
  tasks: Task[];
  /** The racks of the tasks that do not run. */
  racks: Rack[];
}

type Found = Omit<Cause, "parts"> & Pick<Part, "via">;

const UNKNOWN_KEY = "unknown";
const NO_REPORT = "No task or calculation reports a problem with the channel.";

const DELETED: Found = {
  key: "deleted",
  kind: "setup",
  message: "Deleted channel",
  description: "Pick another channel.",
};

const UNSET: Found = {
  key: "unset",
  kind: "unset",
  message: "No channel set",
  description: "Pick a channel in its properties.",
};

const UNMATCHED: Found = {
  key: "unmatched",
  kind: "setup",
  message: "Unknown value",
  description: "The live value names no state.",
};

const UNREADABLE: Found = {
  key: "unreadable",
  kind: "failed",
  message: "Failed to load channel",
  description: "Check the connection to the Core and your access to the channel.",
};

const NO_SAMPLE: Record<"stale" | "missing", Pick<Found, "kind" | "message">> = {
  stale: { kind: "stale", message: "No new data" },
  missing: { kind: "missing", message: "No data yet" },
};

/** @returns whether the client can ask the Core. It still can with a warning. */
export const isConnected = ({ variant }: Records["connection"]): boolean =>
  variant === "success" || variant === "info" || variant === "warning";

/** @returns whether the task runs with no error. */
export const isWorking = ({ status }: Pick<Task, "status">): boolean =>
  status?.details.running === true && status.variant !== "error";

/** @returns the keys of the tasks that write the channel. */
export const writersOf = ({ uses }: Pick<channel.Channel, "uses">): task.Key[] =>
  (uses ?? []).flatMap(({ id, direction }) =>
    direction === "write" && id.type === "task" ? id.key : [],
  );

// Whether the task skips every place that gives the channel its data.
const isDisabled = ({ uses }: Channel, { key }: Task): boolean => {
  const points = uses?.find(
    ({ id, direction }) => id.key === key && direction === "write",
  )?.points;
  return points != null && points.length > 0 && points.every((p) => p.disabled);
};

const byKey = <K, V extends { key: K }>(records: V[]): Map<K, V> =>
  new Map(records.map((record) => [record.key, record]));

/**
 * Finds why the parts in the reports have no good data. It names only what the Core
 * reports: it cannot tell a channel that nothing writes from one whose writer the user
 * may not read.
 * @returns the causes, the one that touches the most parts first. The parts with no
 * known cause come after them, in one cause, and last those with no channel, which lost
 * nothing.
 */
export const resolve = (
  reports: Iterable<[string, Reports.Report]>,
  { connection, ...records }: Records,
): Cause[] => {
  const channels = byKey(records.channels);
  const tasks = byKey(records.tasks);
  const racks = byKey(records.racks);
  const calculations = new Map(records.calculations.map((c) => [c.output, c]));

  const down = ({ key, name, rack, status }: Task): Found => {
    const driver = rack == null ? undefined : racks.get(rack);
    if (driver?.status?.details.running === false)
      return {
        key: `rack:${driver.key}`,
        kind: "failed",
        source: driver.name,
        message: driver.status.message,
        description: driver.status.description,
        opens: task.resourceID(key),
      };
    const isStopped =
      status == null ||
      (!status.details.running &&
        status.variant !== "error" &&
        status.variant !== "loading");
    return {
      key: `task:${key}`,
      kind: "failed",
      source: name,
      message: status?.message ?? "Task not running",
      description: status?.description || (isStopped ? "Start it to get data." : ""),
      opens: task.resourceID(key),
    };
  };

  // What the tasks that write the channel say, or null when one of them works.
  const failureOf = (ch: Channel): Found | null => {
    const writers = writersOf(ch).flatMap((key) => tasks.get(key) ?? []);
    if (writers.length === 0) return null;
    const working = writers.filter(isWorking);
    if (working.length === 0)
      return down(writers.find((t) => t.status?.variant === "error") ?? writers[0]);
    const reading = working.filter((t) => !isDisabled(ch, t));
    if (reading.length === 0)
      return {
        key: `disabled:${working[0].key}`,
        kind: "setup",
        source: working[0].name,
        message: "Channel disabled",
        description: "The task skips the channel. Enable the channel in the task.",
        opens: task.resourceID(working[0].key),
      };
    if (reading.every(task.drifted))
      return {
        key: `undeployed:${reading[0].key}`,
        kind: "setup",
        source: reading[0].name,
        message: "Changes not deployed",
        description:
          "The task runs an older config, which may not hold the channel. Deploy it.",
        opens: task.resourceID(reading[0].key),
      };
    return null;
  };

  const calculationFailureOf = (ch: Channel): Found | null => {
    const calc = calculations.get(ch.key);
    if (calc?.status?.variant !== "error") return null;
    return {
      key: `calculation:${calc.key}`,
      kind: "failed",
      source: channel.displayName(ch),
      message: calc.status.message,
      description: calc.status.description,
      opens: channel.resourceID(ch.key),
    };
  };

  const inputFailureOf = (ch: Channel): Found | null => {
    for (const read of calculations.get(ch.key)?.reads ?? []) {
      const input = channels.get(read);
      if (input == null) continue;
      const found = failureOf(input) ?? calculationFailureOf(input);
      if (found != null)
        return {
          ...found,
          via: `${channel.displayName(ch)} is calculated from ${channel.displayName(input)}.`,
        };
    }
    return null;
  };

  const unexplained = (
    ch: Channel | undefined,
    problem: "stale" | "missing",
  ): Found => {
    const base = NO_SAMPLE[problem];
    if (ch == null) return { ...base, key: UNKNOWN_KEY, description: NO_REPORT };
    const quiet = writersOf(ch)
      .flatMap((key) => tasks.get(key) ?? [])
      .find((t) => isWorking(t) && !isDisabled(ch, t) && !task.drifted(t));
    if (quiet != null) {
      const warning = quiet.status?.variant === "warning" ? quiet.status : null;
      return {
        ...base,
        key: `quiet:${quiet.key}`,
        source: quiet.name,
        message: warning?.message ?? base.message,
        description:
          warning?.description || "The task runs, but sends no value for the channel.",
        opens: task.resourceID(quiet.key),
      };
    }
    const automation = ch.uses?.find(
      ({ id, direction }) => direction === "write" && id.type === "arc",
    );
    if (automation != null)
      return {
        ...base,
        key: `arc:${automation.id.key}`,
        description: "An Arc automation writes the channel.",
        opens: arc.resourceID(automation.id.key),
      };
    return { ...base, key: UNKNOWN_KEY, description: NO_REPORT };
  };

  const causes = new Map<string, Cause>();
  const add = (part: Part, { via, ...found }: Found): void => {
    const cause = map.getOrInsert(causes, found.key, () => ({ ...found, parts: [] }));
    // A part with old data says more than one that never had any.
    if (cause.kind === "missing" && found.kind === "stale") Object.assign(cause, found);
    if (cause.opens?.key !== found.opens?.key) cause.opens = undefined;
    if (cause.parts.at(-1)?.key === part.key) return;
    cause.parts.push(via == null ? part : { ...part, via });
  };

  // Many parts can show one channel, so each channel is worked out once.
  const found = { stale: new Map<number, Found>(), missing: new Map<number, Found>() };
  const causeOf = (key: channel.Key, problem: "stale" | "missing"): Found =>
    map.getOrInsert(found[problem], key, () => {
      const ch = channels.get(key);
      if (ch == null) return unexplained(ch, problem);
      return (
        failureOf(ch) ??
        calculationFailureOf(ch) ??
        inputFailureOf(ch) ??
        unexplained(ch, problem)
      );
    });

  // A group has only the name of its channel, so the parts of none come first.
  const ordered = [...reports].sort(
    compare.by(([, { group }]) => (group == null ? 0 : 1), compare.numbers),
  );
  for (const [key, report] of ordered) {
    const { name, stale, missing, unmatched, unreadable, deleted, unset, group } =
      report;
    const partOf = (channelKey: channel.Key): Part => {
      const ch = channels.get(channelKey);
      const channelName = ch == null ? "" : channel.displayName(ch);
      return { key, name: name || channelName, group };
    };
    const lost = [...stale, ...missing, ...unmatched, ...unreadable];
    // The state of the Core never explains a channel that nobody picked.
    if (unset === true) add(partOf(0), UNSET);
    if (lost.length === 0 && !deleted) continue;
    if (!isConnected(connection)) {
      add(partOf(lost[0] ?? 0), {
        key: "connection",
        kind: "failed",
        source: "Core",
        message: connection.message,
        description: connection.description,
      });
      continue;
    }
    if (deleted) add(partOf(0), DELETED);
    unmatched.forEach((ch) => add(partOf(ch), UNMATCHED));
    unreadable.forEach((ch) => add(partOf(ch), UNREADABLE));
    // The records leave out a deleted channel, and its cause is known.
    const explains = (ch: channel.Key): boolean => !deleted || channels.has(ch);
    for (const ch of stale) if (explains(ch)) add(partOf(ch), causeOf(ch, "stale"));
    for (const ch of missing) if (explains(ch)) add(partOf(ch), causeOf(ch, "missing"));
  }
  return [...causes.values()].sort(
    compare.chain<Cause>(
      compare.by((c) => (c.kind === "unset" ? 1 : 0), compare.numbers),
      compare.by((c) => (c.key === UNKNOWN_KEY ? 1 : 0), compare.numbers),
      compare.by((c) => -countParts(c), compare.numbers),
      compare.by((c) => c.source ?? c.message),
      compare.by((c) => c.key),
    ),
  );
};
