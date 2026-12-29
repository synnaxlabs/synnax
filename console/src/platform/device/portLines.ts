// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, resource, type task } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";

import type { DevicePort } from "@/platform/device/portSource";

/** The channels of one task entry on a port, such as a command and its state. */
export interface PortLine {
  key: string;
  channels: Pick<channel.Payload, "key" | "name">[];
  task: task.Key;
  device: resource.ID;
  address: string;
}

/**
 * Returns the ports that tasks use the channels at, in the order of the ports. On one
 * port, the command that a task reads comes before the state that it writes.
 */
export const portLinesOf = (
  channels: readonly Pick<channel.Channel, "key" | "name" | "uses">[],
): PortLine[] => {
  const lines = new Map<string, PortLine>();
  const uses = channels
    .flatMap(({ key, name, uses = [] }) => uses.map((use) => ({ key, name, ...use })))
    .toSorted(
      (a, b) =>
        Number(a.direction === "write") - Number(b.direction === "write") ||
        compare.natural(a.name, b.name),
    );
  uses.forEach(({ key, name, id, points }) => {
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

export const nameOfLine = ({ channels }: Pick<PortLine, "channels">): string =>
  channels.map(({ name }) => name).join(", ");

export interface LineToPlace extends Pick<PortLine, "key" | "address"> {
  kind: string;
}

/**
 * Finds a port on another device for each line: the port with the same name when it is
 * free, or else the next free one of its kind. A line that no port is left for is
 * absent, and a port that needs an accessory is never picked.
 */
export const placeLines = (
  lines: readonly LineToPlace[],
  ports: readonly DevicePort[],
): Map<string, string> => {
  const placed = new Map<string, string>();
  const taken = new Set<string>();
  const place = (
    { key, kind }: LineToPlace,
    fits: (port: DevicePort) => boolean,
  ): void => {
    const port = ports.find(
      (p) => p.kind === kind && p.free && !taken.has(p.terminal) && fits(p),
    );
    if (port == null) return;
    placed.set(key, port.address);
    taken.add(port.terminal);
  };
  lines.forEach((line) => place(line, ({ address }) => address === line.address));
  lines.forEach((line) => {
    if (!placed.has(line.key)) place(line, ({ connector }) => connector == null);
  });
  return placed;
};

export interface DescribePortChangesArgs {
  changes: task.PortChanges;
  /** Every port in the dialog, which gives the channels their names. */
  lines: readonly PortLine[];
  /** The channels that the person picked a new port for. */
  picked: ReadonlySet<channel.Key>;
  /** Names the channels at a port before the change. */
  nameAt: (port: task.Port) => string | undefined;
  /** Names a port as a person calls it. */
  labelAt: (port: task.Port) => string;
  /** The channels whose tare a task holds. */
  tared: ReadonlySet<channel.Key>;
}

const MOST_SWAPS = 3;

/** Returns the moves that make room for the channels that the person picked. */
export const swapsOf = (
  moved: task.PortChanges["moved"],
  picked: ReadonlySet<channel.Key>,
): task.PortChanges["moved"] =>
  moved.filter(({ channels }) => !channels.some((key) => picked.has(key)));

/** Says what a change of ports does besides the moves that the person picked. */
export const describePortChanges = ({
  changes: { moved, created, emptied, needs },
  lines,
  picked,
  nameAt,
  labelAt,
  tared,
}: DescribePortChangesArgs): string[] => {
  const names = new Map(
    lines.flatMap(({ channels }) => channels.map(({ key, name }) => [key, name])),
  );
  const swaps = swapsOf(moved, picked);
  const sentences =
    swaps.length > MOST_SWAPS
      ? [`${swaps.length} other channels take the ports that these leave.`]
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
  needs.forEach(({ channel, address }) =>
    sentences.push(
      `Check ${names.get(channel) ?? "another channel"}, which still uses ${address}.`,
    ),
  );
  const lost = moved.flatMap(({ channels }) =>
    channels.filter((c) => tared.has(c)).map((c) => names.get(c) ?? "a channel"),
  );
  if (lost.length > 0) sentences.push(`Clears the tare of ${lost.join(", ")}.`);
  return sentences;
};
