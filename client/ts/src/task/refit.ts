// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import * as z from "zod";

import { channel } from "@/channel";
import { NotFoundError } from "@/errors";
import type { project } from "@/project";
import type { resource } from "@/resource";
import { sourceChangeReqZ, sourceChangesZ } from "@/task/source";
import { keyZ } from "@/task/types.gen";

/** The port that a channel gets on a new device. */
export interface NewPort {
  /** The channel, by its key or its path. */
  channel: channel.Lookup;
  /**
   * The port, such as "AIN9" on a LabJack or "ai9" on an NI device. The number alone is
   * enough. Without it, the channel is switched off.
   */
  port?: string | number;
}

/** The options of a replace of a device. */
export interface RefitOptions {
  /** The port of each channel that does not fit the model of the new device. */
  ports?: NewPort[];
  /**
   * The project to read each channel path in. Without it, a path that several projects
   * hold is an error.
   */
  project?: project.Lookup;
  /** Whether to return what would change, and change nothing. */
  dryRun?: boolean;
}

const unfitZ = z.object({
  channels: channel.keyZ.array(),
  /** The port that they had. */
  address: z.string(),
  task: keyZ,
  /** Why they cannot stay there. */
  reason: z.string(),
  /** Whether no other port of the new device can take them. */
  noAddress: z.boolean(),
});
/** The channels of one task entry that cannot stay at their port on a new device. */
export interface Unfit extends z.infer<typeof unfitZ> {}

const refitZ = sourceChangesZ.extend({ unfit: unfitZ.array() });
/**
 * How the tasks of a device changed to fit the ports of another model. `unfit` also
 * holds the channels that got another port.
 */
export interface Refit extends z.infer<typeof refitZ> {}

/**
 * What a device client needs to change the tasks of its devices.
 * @internal
 */
export interface RefitConfig {
  /** Returns the channel of each lookup, in order. */
  lookUpChannels: (
    lookups: channel.Lookup[],
    project?: project.Lookup,
  ) => Promise<channel.Payload[]>;
  /** Fetches the tasks that use the device into the cache. */
  refreshTasks: (device: resource.ID) => Promise<void>;
}

const refitReqZ = z.object({
  key: z.string(),
  replacement: z.string(),
  changes: sourceChangeReqZ.array(),
  disable: channel.keyZ.array(),
  dryRun: z.boolean(),
});

/**
 * Asks the Core at path to replace the device under key, and to fit its tasks.
 * @internal
 */
export const sendRefit = async (
  unary: UnaryClient,
  { lookUpChannels }: Pick<RefitConfig, "lookUpChannels">,
  path: string,
  key: string,
  replacement: string,
  { ports = [], project, dryRun = false }: RefitOptions,
): Promise<Refit> => {
  const channels =
    ports.length === 0
      ? []
      : await lookUpChannels(
          ports.map((p) => p.channel),
          project,
        );
  const changes: z.input<typeof sourceChangeReqZ>[] = [];
  const disable: channel.Key[] = [];
  for (const [i, { channel: lookup, port }] of ports.entries()) {
    const ch = channels[i];
    if (ch == null) throw new NotFoundError(`Channel ${lookup} not found`);
    if (port == null) disable.push(ch.key);
    else changes.push({ channel: ch.key, to: port.toString() });
  }
  return await unary.send(
    path,
    { key, replacement, changes, disable, dryRun },
    refitReqZ,
    refitZ,
  );
};

/**
 * @returns whether a refit changed a task.
 * @internal
 */
export const changedTask = ({ moved, unfit, adjusted }: Refit): boolean =>
  [moved, unfit, adjusted].some((changes) => changes.length > 0);
