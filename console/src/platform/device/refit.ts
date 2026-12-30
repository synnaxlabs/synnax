// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource, Synnax, task } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

import type { ReplaceParams } from "@/platform/device/adapter";
import type { DeviceAddress, SourceConfig } from "@/platform/device/sourceConfig";
import {
  describeAllOff,
  describeNotes,
  nameOfLine,
  sourceLinesOf,
} from "@/platform/device/sourceLines";

/** What a replace with another model needs to know about the devices of one type. */
export interface RefitConfig {
  /** The places on the devices, which channels that do not fit can go to. */
  source: SourceConfig & Required<Pick<SourceConfig, "addresses">>;
  /** Returns what a replace would change, and changes nothing. */
  plan: (client: Synnax, params: ReplaceParams) => Promise<task.Refit>;
}

/** The channels of a task entry that cannot stay at their address on a new device. */
export interface UnfitLine {
  key: string;
  channel: channel.Key;
  name: string;
  reason: string;
  /** The free addresses that can take the channels. */
  options: DeviceAddress[];
  /** Whether the new device has no address for them, free or not. */
  noAddress: boolean;
}

/** What a person needs to see before a device of another model replaces one. */
export interface Fit {
  lines: UnfitLine[];
  /** What the replace changes while no line has an address. */
  plan: task.Refit;
  names: Record<channel.Key, string>;
  tasks: Record<task.Key, string>;
}

/** Retrieves how the channels of the device with id fit the replacement. */
export const retrieveFit = async (
  client: Synnax,
  { source: { addresses }, plan: planReplace }: RefitConfig,
  id: resource.ID,
  replacement: string,
): Promise<Fit> => {
  const where = { devices: [id] };
  const [plan, channels, tasks, places = []] = await Promise.all([
    planReplace(client, { key: id.key, replacement }),
    client.channels.retrieve({ where, includeUses: true }),
    client.tasks.retrieve({ where }),
    addresses.retrieve(client, replacement, []),
  ]);
  const used = sourceLinesOf(channels).filter(({ device }) => device.key === id.key);
  const isAt = (line: (typeof used)[number], u: task.Unfit): boolean =>
    line.task === u.task &&
    line.address === u.address &&
    line.channels.some(({ key }) => u.channels.includes(key));
  const taken = new Set(
    used
      .filter((line) => !plan.unfit.some((u) => isAt(line, u)))
      .map((line) => places.find((p) => p.address === line.address)?.terminal),
  );
  const names = Object.fromEntries(channels.map(({ key, name }) => [key, name]));
  const lines = plan.unfit.map((u): UnfitLine => {
    const line = used.find((l) => isAt(l, u));
    const taskType = tasks.find(({ key }) => key === u.task)?.type ?? "";
    const kind = addresses.kindOf({ address: u.address, taskType });
    return {
      key: `${u.task}/${u.address}/${u.channels.join()}`,
      channel: u.channels[0],
      name: line == null ? names[u.channels[0]] : nameOfLine(line),
      reason: strings.capitalize(u.reason),
      noAddress: u.noAddress,
      options: u.noAddress
        ? []
        : places.filter((p) => p.kind === kind && !taken.has(p.terminal)),
    };
  });
  return {
    lines,
    plan,
    names,
    tasks: Object.fromEntries(tasks.map(({ key, name }) => [key, name])),
  };
};

export interface DescribeRefitArgs extends Pick<Fit, "names" | "tasks"> {
  plan: task.Refit;
  /** The lines that have no address. */
  off: readonly Pick<UnfitLine, "name">[];
}

/** Says what a replace with another model changes in the tasks of the device. */
export const describeRefit = ({
  plan: { adjusted, allOff },
  off,
  names,
  tasks,
}: DescribeRefitArgs): string[] => {
  const sentences = describeNotes(
    adjusted,
    new Map(Object.entries(names).map(([key, name]) => [Number(key), name])),
  );
  if (off.length === 1)
    sentences.push(`${off[0].name} stays in its task, switched off.`);
  else if (off.length > 1)
    sentences.push(`${off.length} channels stay in their tasks, switched off.`);
  if (allOff.length > 0)
    sentences.push(describeAllOff(allOff.map((key) => tasks[key] ?? key)));
  return sentences;
};
