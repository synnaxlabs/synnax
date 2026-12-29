// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unique } from "@synnaxlabs/x";
import * as z from "zod";

import { channel } from "@/channel";
import type { project } from "@/project";
import { resource } from "@/resource";
import { type Key, keyZ } from "@/task/types.gen";

/** A channel to put on another port. */
export interface PortChange {
  /** The channel, by its key or its path. */
  channel: channel.Lookup;
  /**
   * The port to put it on, such as "AIN9" on a LabJack, or "ai9" and "port0/line3" on
   * an NI device. For a port with a number, the number alone is enough.
   */
  port: string | number;
  /**
   * The key or the name of the device that has the port. Defaults to the device that
   * the channel is on now.
   */
  device?: string;
  /**
   * The port that the channel leaves. Only a channel that tasks use at several ports
   * needs it. Give the device too when both ports have one name.
   */
  from?: { port: string; device?: resource.ID };
  /** The task that takes the channel, when several tasks use the device. */
  task?: Key;
}

/** The options of a change of ports. */
export interface ChangePortOptions {
  /**
   * The project to read each channel path in. Without it, a path that several projects
   * hold is an error.
   */
  project?: project.Lookup;
  /**
   * Whether a channel that holds a port of a change gets the port that the change
   * leaves. Without it, a taken port is an error.
   */
  swap?: boolean;
  /** Whether to return what would change, and change nothing. */
  dryRun?: boolean;
  /**
   * Whether to restart the running tasks that changed, so that the change takes effect.
   * Without it, they keep their old ports until their next start.
   */
  deploy?: boolean;
}

const portZ = z.object({
  device: resource.idZ,
  address: z.string(),
  deviceName: z.string(),
  task: keyZ,
  taskName: z.string(),
});
/** A port of a device, and the task that uses it. */
export interface Port extends z.infer<typeof portZ> {}

const portMoveZ = z.object({
  channels: channel.keyZ.array(),
  from: portZ,
  to: portZ,
});
/**
 * The channels of one task entry that went to another port: an output moves with its
 * state. A channel that gave its port up in a swap has its own move.
 */
export interface PortMove extends z.infer<typeof portMoveZ> {}

const portNeedZ = z.object({ channel: channel.keyZ, address: z.string() });
/**
 * A thermocouple whose cold junction is no longer beside it. Its entry still names the
 * port at address.
 */
export interface PortNeed extends z.infer<typeof portNeedZ> {}

/** Zod schema for {@link PortChanges}. */
export const portChangesZ = z.object({
  moved: portMoveZ.array(),
  created: keyZ.array(),
  emptied: keyZ.array(),
  needs: portNeedZ.array(),
  stop: keyZ.array(),
  deploy: keyZ.array(),
});
/**
 * What a change of ports did. The running tasks take it once each task of `stop` stops,
 * and then each task of `deploy` starts, in order.
 */
export interface PortChanges extends z.infer<typeof portChangesZ> {}

const spotZ = z.object({ device: resource.idZ.optional(), address: z.string() });

/** Zod schema for the request of a change of ports. */
export const changePortReqZ = z.object({
  changes: z
    .object({
      channel: channel.keyZ,
      to: spotZ,
      device: z.string().optional(),
      from: spotZ.optional(),
      task: keyZ.optional(),
    })
    .array(),
  swap: z.boolean(),
  dryRun: z.boolean(),
});

/** @returns the request for changes, whose channels have keys, in order. */
export const changePortReq = (
  changes: PortChange[],
  keys: channel.Key[],
  { swap = false, dryRun = false }: ChangePortOptions,
): z.input<typeof changePortReqZ> => ({
  changes: changes.map(({ port, device, from, task }, i) => ({
    channel: keys[i],
    to: { address: port.toString() },
    device,
    from: from && { device: from.device, address: from.port },
    task,
  })),
  swap,
  dryRun,
});

/** @returns the keys of the tasks that a change of ports changed or made. */
export const changedTasks = ({ moved }: PortChanges): Key[] =>
  unique.unique(moved.flatMap(({ from, to }) => [from.task, to.task]));
