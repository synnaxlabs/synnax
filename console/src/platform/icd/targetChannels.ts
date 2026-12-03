// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bus, channel, type device, type Synnax } from "@synnaxlabs/client";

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
    key: (field) => `${key}#${field.key}`,
    name: (field) => Write.commandName(prefix, field),
  };
};

/**
 * Gives each channel binding of an enabled target a command channel that its field
 * takes, as targetNaming names it. Rewrites the bindings of targets in place. Reuses
 * the channels in stored, and adds each channel to stored as it creates it, so a deploy
 * that fails partway keeps them for the next.
 */
export const configureTargets = async (
  client: Synnax,
  targets: bus.WriteTarget[],
  dev: Pick<device.Device, "name">,
  stored: Record<string, channel.Key>,
): Promise<void> => {
  const device = channel.escapeInvalidName(dev.name);
  for (const target of targets)
    if (!target.disabled)
      await Write.configureChannels(
        client,
        stored,
        target,
        targetNaming(device, targets, target.key),
      );
};
