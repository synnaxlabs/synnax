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

/** A channel to give another source, or an output to send somewhere else. */
export interface SourceChange {
  /** The channel, by its key or its path. */
  channel: channel.Lookup;
  /**
   * The place on the device to go to: a port such as "AIN9" on a LabJack or "ai9" on
   * an NI device, an entry of an EtherCAT device, a register, a tag, or a node ID. For
   * a port with a number, the number alone is enough.
   */
  address: string | number;
  /**
   * The key or the name of the device to go to. Defaults to the device that the channel
   * is on now.
   */
  device?: string;
  /**
   * The address that the channel leaves, the key or the name of its device, or both.
   * Only a channel that tasks use at several addresses needs it.
   */
  from?: { address?: string; device?: string };
  /** The task that takes the channel, when several tasks use the device. */
  task?: Key;
}

/** The options of a change of source. */
export interface ChangeSourceOptions {
  /**
   * The project to read each channel path in. Without it, a path that several projects
   * hold is an error.
   */
  project?: project.Lookup;
  /**
   * Whether a channel that is at the address of a change goes to the one that the
   * change leaves. Without it, an address in use is an error.
   */
  swap?: boolean;
  /** Whether to return what would change, and change nothing. */
  dryRun?: boolean;
  /**
   * Whether to deploy and restart the running tasks that changed, so that the change
   * takes effect. Without it, they use the old source until their next start.
   */
  deploy?: boolean;
}

const placeZ = z.object({
  device: resource.idZ,
  address: z.string(),
  deviceName: z.string(),
  task: keyZ,
  taskName: z.string(),
});
/** A place on a device, and the task that uses it. */
export interface Place extends z.infer<typeof placeZ> {}

const sourceMoveZ = z.object({
  channels: channel.keyZ.array(),
  from: placeZ,
  to: placeZ,
});
/**
 * The channels of one task entry that went to another place: an output moves with its
 * state. A channel that gave its place up in a swap has its own move.
 */
export interface SourceMove extends z.infer<typeof sourceMoveZ> {}

const sourceNeedZ = z.object({ channel: channel.keyZ, address: z.string() });
/**
 * A channel that also uses a port that did not move with it, such as the cold junction
 * of a thermocouple or the terminal of a counter. Its entry still names that port.
 */
export interface SourceNeed extends z.infer<typeof sourceNeedZ> {}

const sourceNoteZ = z.object({ channels: channel.keyZ.array(), note: z.string() });
/** What some channels lose at their new source, such as a part of their range. */
export interface SourceNote extends z.infer<typeof sourceNoteZ> {}

/** Zod schema for {@link SourceChanges}. */
export const sourceChangesZ = z.object({
  moved: sourceMoveZ.array(),
  created: keyZ.array(),
  /** The tasks that have no channels left. */
  emptied: keyZ.array(),
  /** The tasks whose channels are now all switched off. */
  allOff: keyZ.array(),
  /** What channels lose at their new source, one for each kind of loss. */
  adjusted: sourceNoteZ.array(),
  /** The channels whose tare ends: they read another way now, or are switched off. */
  clearedTares: channel.keyZ.array(),
  needs: sourceNeedZ.array(),
  stop: keyZ.array(),
  deploy: keyZ.array(),
});
/**
 * What a change of source did. The running tasks take it once `client.tasks.redeploy`
 * deploys each task of `deploy`, stops each task of `stop`, then starts each task of
 * `deploy`, in order.
 */
export interface SourceChanges extends z.infer<typeof sourceChangesZ> {}

/** Zod schema for one change of a {@link changeSourceReqZ}. */
export const sourceChangeReqZ = z.object({
  channel: channel.keyZ,
  to: z.string(),
  device: z.string().optional(),
  from: z.string().optional(),
  fromDevice: z.string().optional(),
  task: keyZ.optional(),
});

/** Zod schema for the request of a change of source. */
export const changeSourceReqZ = z.object({
  changes: sourceChangeReqZ.array(),
  swap: z.boolean(),
  dryRun: z.boolean(),
});

/** @returns the request for changes, whose channels have keys, in order. */
export const changeSourceReq = (
  changes: SourceChange[],
  keys: channel.Key[],
  { swap = false, dryRun = false }: ChangeSourceOptions,
): z.input<typeof changeSourceReqZ> => ({
  changes: changes.map(({ address, device, from, task }, i) => ({
    channel: keys[i],
    to: address.toString(),
    device,
    from: from?.address,
    fromDevice: from?.device,
    task,
  })),
  swap,
  dryRun,
});

/** @returns the keys of the tasks that a change of source changed or made. */
export const changedTasks = ({ moved }: SourceChanges): Key[] =>
  unique.unique(moved.flatMap(({ from, to }) => [from.task, to.task]));
