// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, Synnax, task } from "@synnaxlabs/client";
import type { z } from "zod";

import { Task } from "@/platform/task";

/** An entry that puts a new channel on a port. */
export interface NewEntry {
  entry: Task.NamedEntry;
  /** The last entry of its kind in the task. */
  neighbor?: Task.NamedEntry;
  /** How many entries of its kind the task has. */
  count: number;
  /** The entries that the task has. */
  channels: Task.NamedEntry[];
}

/** One way that a task can use a port, such as a digital input. */
export interface PortUse {
  /** What a task form calls it, such as "Digital input". */
  label: string;
  /** The type of the tasks that use ports this way. */
  taskType: string;
  /** The address of the port in such a task, such as "DIO4" for the terminal FIO4. */
  address: string;
  /** Whether the task sends a command to the port and reads its state back. */
  output: boolean;
  /** Whether a new entry copies the settings of its neighbor. */
  copies: boolean;
  /** Returns the values of a new task on the device. */
  createTask: (client: Synnax) => Promise<task.New>;
  /**
   * Creates an entry on the port, as the form of the task does, given the config of the
   * task that gets it. Returns null for a config that does not parse.
   */
  createEntry: (config: unknown) => NewEntry | null;
  /**
   * Returns the channels of a task that could move to the port: the ones its entries of
   * this kind save, or the commands of an output.
   */
  channelsOf: (config: unknown) => channel.Key[];
}

export interface CreatePortUseParams<
  C extends Task.Channel,
  S extends task.Schemas,
> extends Pick<PortUse, "label" | "taskType" | "address" | "output"> {
  /** The key of the device that has the port. */
  device: string;
  config: z.ZodType<{ channels: C[] }>;
  getInitialValues: Task.GetInitialValues<S>;
  /** Creates an entry on the port, which copies the settings of copied. */
  create: (copied?: C) => C;
  /** Whether an entry is of the kind that the port takes. Defaults to all of them. */
  fits?: (channel: C) => boolean;
  /** Defaults to true. Set it to false for a kind that has no settings. */
  copies?: boolean;
}

/** Creates a use of a port by the tasks of one type. */
export const createPortUse = <C extends Task.Channel, S extends task.Schemas>({
  label,
  taskType,
  address,
  output,
  device,
  config: schema,
  getInitialValues,
  create,
  fits = () => true,
  copies = true,
}: CreatePortUseParams<C, S>): PortUse => ({
  label,
  taskType,
  address,
  output,
  copies,
  createTask: async (client) => {
    const {
      status: _,
      key: __,
      ...initial
    } = await getInitialValues({ client, deviceKey: device, deviceKeys: [device] });
    return { ...initial, config: { ...initial.config, channels: [] } };
  },
  createEntry: (config) => {
    const parsed = schema.safeParse(config);
    if (!parsed.success) return null;
    const { channels } = parsed.data;
    const peers = channels.filter(fits);
    const neighbor = peers.at(-1);
    return {
      entry: create(copies ? neighbor : undefined),
      neighbor,
      count: peers.length,
      channels,
    };
  },
  channelsOf: (config) =>
    (schema.safeParse(config).data?.channels ?? []).filter(fits).flatMap((entry) =>
      Task.nameFieldsOf(entry)
        .slice(0, 1)
        .map((field) => Task.channelIn(entry, field)),
    ),
});
