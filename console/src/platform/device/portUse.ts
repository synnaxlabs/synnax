// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax, task } from "@synnaxlabs/client";
import type { z } from "zod";

import type { Task } from "@/platform/task";

/** An entry that puts a new channel on a port. */
export interface NewEntry {
  entry: Task.NamedEntry;
  /** The entry of the task whose settings the new one copies. */
  copied?: Task.NamedEntry;
}

/** One way that a task can use a port, such as a digital input. */
export interface PortUse {
  /** What a task form calls it, such as "Digital input". */
  label: string;
  /** The type of the tasks that use ports this way. */
  taskType: string;
  /** Returns the values of a new task on the device. */
  createTask: (client: Synnax) => Promise<task.New>;
  /**
   * Creates an entry on the port, as the form of the task does, given the config of the
   * task that gets it. Returns null for a config that does not parse.
   */
  createEntry: (config: unknown) => NewEntry | null;
}

export interface CreatePortUseParams<
  C extends Task.Channel,
  S extends task.Schemas,
> extends Pick<PortUse, "label" | "taskType"> {
  /** The key of the device that has the port. */
  device: string;
  config: z.ZodType<{ channels: C[] }>;
  getInitialValues: Task.GetInitialValues<S>;
  /** Creates an entry on the port, which copies the settings of copied. */
  create: (channels: C[], copied?: C) => C;
  /** Picks the entry to copy. Defaults to the last one. */
  pick?: (channels: C[]) => C | undefined;
}

/** Creates a use of a port by the tasks of one type. */
export const createPortUse = <C extends Task.Channel, S extends task.Schemas>({
  label,
  taskType,
  device,
  config: schema,
  getInitialValues,
  create,
  pick = (channels) => channels.at(-1),
}: CreatePortUseParams<C, S>): PortUse => ({
  label,
  taskType,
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
    const copied = pick(channels);
    return { entry: create(channels, copied), copied };
  },
});
