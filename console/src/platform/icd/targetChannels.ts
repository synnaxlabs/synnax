// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bus, channel, device, type Synnax, type task } from "@synnaxlabs/client";
import * as z from "zod";

import { sourcePrefix } from "@/platform/icd/sources";
import { Write } from "@/platform/icd/write";

/**
 * @param device - The escaped name of the device.
 * @returns the naming of the command channels of the target with key: each is keyed
 * `<target>#<field>`, and named after the device and the position of the target, such
 * as `port_2_valve_cmd`.
 */
export const targetNaming = (
  device: string,
  targets: bus.WriteTarget[],
  key: string,
): Write.ChannelNaming => {
  const prefix = sourcePrefix(device, targets, key);
  return {
    address: key,
    name: (field) => Write.commandName(prefix, field),
  };
};

/**
 * @param deviceName - The escaped name of the device.
 * @returns the targets of a task, keyed and named as targetNaming names them.
 */
export const commandTargets = (
  deviceName: string,
  targets: bus.WriteTarget[],
): Write.CommandTarget[] =>
  targets.map((t) => ({ ...t, naming: targetNaming(deviceName, targets, t.key) }));

const configZ = z.object({ device: device.keyZ, targets: bus.writeTargetZ.array() });

/**
 * Reads the targets of the other tasks that send ICD messages to a device.
 * @param deviceName - The escaped name of the device.
 */
export const othersParams = (
  deviceName: string,
): Write.OthersParams<z.infer<typeof configZ>> => ({
  config: configZ,
  targetsOf: ({ targets }) => commandTargets(deviceName, targets),
});

export interface ConfigureTargetsParams {
  /** The type of the task. */
  type: string;
  /** The key of the task. */
  task: task.Key;
}

/**
 * Gives each channel binding of an enabled target a command channel that its field
 * takes, as targetNaming names it. Rewrites the bindings of targets in place. Reuses
 * the channels in stored, and adds each channel to stored as it creates it, so a deploy
 * that fails partway keeps them for the next. Never takes a channel that another task
 * of type on the device uses.
 */
export const configureTargets = async (
  client: Synnax,
  targets: bus.WriteTarget[],
  dev: Pick<device.Device, "key" | "name">,
  stored: Record<string, channel.Key>,
  { type, task }: ConfigureTargetsParams,
): Promise<void> => {
  const name = channel.escapeInvalidName(dev.name);
  await Write.configureChannels(
    client,
    stored,
    commandTargets(name, targets),
    await Write.retrieveOthers(
      client,
      { type, task, device: dev.key },
      othersParams(name),
    ),
  );
};
