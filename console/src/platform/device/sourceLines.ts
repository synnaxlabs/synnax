// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, resource, type task } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";

import type { DeviceAddress } from "@/platform/device/sourceConfig";

/** The channels of one task entry at an address, such as a command and its state. */
export interface SourceLine {
  key: string;
  /** Each name is the text that people see: the handle of a channel with no name. */
  channels: Pick<channel.Payload, "key" | "name">[];
  task: task.Key;
  device: resource.ID;
  address: string;
  /** Whether the task sends a channel to the device, as the command of a valve. */
  output: boolean;
}

/**
 * Returns the addresses that tasks use the channels at, in order. At one address, the
 * command that a task reads comes before the state that it writes.
 */
export const sourceLinesOf = (
  channels: readonly Pick<channel.Channel, "key" | "name" | "handle" | "uses">[],
): SourceLine[] => {
  const lines = new Map<string, SourceLine>();
  const uses = channels
    .flatMap((ch) => {
      const { key, uses = [] } = ch;
      const name = channel.displayName(ch);
      return uses.map((use) => ({ key, name, ...use }));
    })
    .toSorted(
      (a, b) =>
        Number(a.direction === "write") - Number(b.direction === "write") ||
        compare.natural(a.name, b.name),
    );
  uses.forEach(({ key, name, id, points, direction }) => {
    if (id.type !== "task") return;
    points.forEach(({ device, address }) => {
      if (device == null || address === "") return;
      const lineKey = `${id.key}/${device.key}/${address}`;
      const line = lines.get(lineKey);
      if (line == null)
        lines.set(lineKey, {
          key: lineKey,
          channels: [{ key, name }],
          task: id.key,
          device,
          address,
          output: direction === "read",
        });
      // A task that reads and writes a channel is two of its uses.
      else if (line.channels.every((c) => c.key !== key))
        line.channels.push({ key, name });
    });
  });
  return [...lines.values()].toSorted(
    (a, b) =>
      compare.natural(a.device.key, b.device.key) ||
      compare.natural(a.address, b.address),
  );
};

/** Names what the lines change, as the page of a channel does. */
export const wordFor = (
  lines: readonly Pick<SourceLine, "output">[],
): "source" | "output" => (lines.every(({ output }) => output) ? "output" : "source");

export const nameOfLine = ({ channels }: Pick<SourceLine, "channels">): string =>
  channels.map(({ name }) => name).join(", ");

export interface LineToPlace extends Pick<SourceLine, "key" | "address"> {
  kind: string;
}

/**
 * Finds a place on another device for each line: the one with the same address when it
 * is free, or else the next free one of its kind. A line that no place is left for is
 * absent, and a place that needs an accessory is never picked.
 */
export const placeLines = (
  lines: readonly LineToPlace[],
  addresses: readonly DeviceAddress[],
): Map<string, string> => {
  const placed = new Map<string, string>();
  const taken = new Set<string>();
  const place = (
    { key, kind }: LineToPlace,
    fits: (to: DeviceAddress) => boolean,
  ): void => {
    const to = addresses.find(
      (p) => p.kind === kind && p.free && !taken.has(p.terminal) && fits(p),
    );
    if (to == null) return;
    placed.set(key, to.address);
    taken.add(to.terminal);
  };
  lines.forEach((line) => place(line, ({ address }) => address === line.address));
  lines.forEach((line) => {
    if (!placed.has(line.key)) place(line, ({ connector }) => connector == null);
  });
  return placed;
};

export interface DescribeChangesArgs {
  changes: task.SourceChanges;
  /** Every line in the dialog, which gives the channels their names. */
  lines: readonly SourceLine[];
  /** The channels that the person picked a new address for. */
  picked: ReadonlySet<channel.Key>;
  /** Names the channels at a place before the change. */
  nameAt: (place: task.Place) => string | undefined;
  /** Names a place as a person calls it. */
  labelAt: (place: task.Place) => string;
}

const MOST_NAMES = 3;

/** Says what channels lose at their new places, and which ones to check. */
export const describeLosses = (
  {
    adjusted,
    needs,
    clearedTares,
  }: Pick<task.SourceChanges, "adjusted" | "needs" | "clearedTares">,
  names: ReadonlyMap<channel.Key, string>,
): string[] => {
  const sentences = adjusted.map(({ channels, note }) => {
    const name = channels.length === 1 ? names.get(channels[0]) : undefined;
    return `${name ?? `${channels.length} channels`}: ${note}.`;
  });
  needs.forEach(({ channel, address }) =>
    sentences.push(
      `Check ${names.get(channel) ?? "another channel"}, which still uses ${address}.`,
    ),
  );
  const tared =
    clearedTares.length > MOST_NAMES
      ? `${clearedTares.length} channels`
      : clearedTares.map((key) => names.get(key) ?? "a channel").join(", ");
  if (tared !== "") sentences.push(`Clears the tare of ${tared}.`);
  return sentences;
};

/** Says that the tasks with the names have no channels on. */
export const describeAllOff = (names: readonly string[]): string =>
  names.length === 1
    ? `${names[0]} has no channels on, so it cannot start.`
    : `${names.join(", ")} have no channels on, so they cannot start.`;

/** Returns the moves that make room for the channels that the person picked. */
export const swapsOf = (
  moved: task.SourceChanges["moved"],
  picked: ReadonlySet<channel.Key>,
): task.SourceChanges["moved"] =>
  moved.filter(({ channels }) => !channels.some((key) => picked.has(key)));

/** Says what a change of source does besides the moves that the person picked. */
export const describeChanges = ({
  changes: { moved, created, emptied, allOff, ...losses },
  lines,
  picked,
  nameAt,
  labelAt,
}: DescribeChangesArgs): string[] => {
  const names = new Map(
    lines.flatMap(({ channels }) => channels.map(({ key, name }) => [key, name])),
  );
  const swaps = swapsOf(moved, picked);
  swaps.forEach(({ channels, from }) => {
    const name = nameAt(from);
    if (channels.length === 1 && name != null) names.set(channels[0], name);
  });
  const sentences =
    swaps.length > MOST_NAMES
      ? [`${swaps.length} other channels swap with these.`]
      : swaps.map(({ channels, from, to }) => {
          const [noun, verb] =
            channels.length > 1 ? ["channels", "go"] : ["channel", "goes"];
          const name = nameAt(from) ?? `The ${noun} on ${labelAt(from)}`;
          const same = resource.idsEqual(from.device, to.device);
          const device = same || to.deviceName === "" ? "" : ` on ${to.deviceName}`;
          return `${name} ${verb} to ${labelAt(to)}${device}.`;
        });
  const tasks = new Map(
    moved.flatMap(({ from, to }) => [
      [from.task, from.taskName],
      [to.task, to.taskName],
    ]),
  );
  const namesOf = (keys: task.Key[]): string =>
    keys.map((key) => tasks.get(key) ?? key).join(", ");
  const joined = new Set(
    moved
      .filter(({ from, to }) => from.task !== to.task && !created.includes(to.task))
      .filter(({ channels }) => channels.some((c) => picked.has(c)))
      .map(({ to }) => to.task),
  );
  if (created.length > 0) sentences.push(`Creates the task ${namesOf(created)}.`);
  if (joined.size > 0) sentences.push(`Adds to the task ${namesOf([...joined])}.`);
  if (emptied.length > 0)
    sentences.push(
      `${namesOf(emptied)} ${emptied.length > 1 ? "have" : "has"} no channels left.`,
    );
  if (allOff.length > 0)
    sentences.push(describeAllOff(allOff.map((key) => tasks.get(key) ?? key)));
  sentences.push(...describeLosses(losses, names));
  return sentences;
};
