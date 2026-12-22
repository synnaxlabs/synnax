// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, NotFoundError, type rack, type Synnax } from "@synnaxlabs/client";
import { deep, errors, primitive, unique } from "@synnaxlabs/x";

import { Device } from "@/feature/ni/device";
import { Device as PlatformDevice } from "@/platform/device";
import { Task } from "@/platform/task";

type Kind = "analogInput" | "counterInput" | "digitalInput";

interface ReadChannel extends Task.Channel {
  device?: string;
  channel: channel.Key;
}

/** How a read task stores the data channels of its kind on a device. */
export interface ReadSpec<C extends ReadChannel> {
  kind: Kind;
  /** The prefix of the index channel's name, such as "ai". */
  prefix: string;
  dataType: channel.New["dataType"];
  /** The key of a channel's port or line among the channels of its device. */
  keyOf: (channel: C) => string;
  name: (channel: C, device: Device.View) => string;
}

const exists = async (client: Synnax, key: channel.Key): Promise<boolean> => {
  if (primitive.isZero(key)) return false;
  try {
    await client.channels.retrieve(key);
    return true;
  } catch (e) {
    if (NotFoundError.matches(e)) return false;
    throw errors.fromUnknown(e);
  }
};

const configureDevice = async <C extends ReadChannel>(
  client: Synnax,
  dev: Device.Target<Kind>,
  channels: C[],
  spec: ReadSpec<C>,
): Promise<void> => {
  const stored = dev.channels;
  const before = deep.copy(stored);
  const identifier = channel.escapeInvalidName(dev.identifier ?? "");
  const indexName = `${identifier}_${spec.prefix}_time`;
  const found = await Task.planChannels(client, (planner) =>
    Task.retrieveSharedIndex(
      planner,
      Object.values(stored.channels).map((key) => planner.retrieveVisible(key)),
      indexName,
    ),
  );
  const created: channel.Key[] = [];
  let modified = false;
  try {
    const toCreate: C[] = [];
    for (const c of Task.firstPerPort(channels, spec.keyOf))
      if (!(await exists(client, stored.channels[spec.keyOf(c)]))) toCreate.push(c);
    if (toCreate.length > 0) {
      modified = true;
      let index = found;
      if (primitive.isZero(index))
        index = await Task.createSharedIndex(client, indexName, created);

      const createdChannels = await Task.createChannels(
        client,
        toCreate.map((c) => ({
          name: spec.name(c, dev),
          dataType: spec.dataType,
          index,
        })),
      );
      createdChannels.forEach((key, i) => {
        stored.channels[spec.keyOf(toCreate[i])] = key;
      });
    }
  } finally {
    if (modified)
      await Device.writeChannels(
        client,
        dev.key,
        spec.kind,
        before,
        stored,
        created.at(0),
      );
  }
};

/**
 * Creates the index and data channels that the channels of a read task need on their
 * devices, and sets the data channel of each.
 *
 * @returns the rack of the first device.
 */
export const configureRead = async <C extends ReadChannel>(
  client: Synnax,
  channels: C[],
  spec: ReadSpec<C>,
): Promise<rack.Key> => {
  const keys = unique.unique(
    channels.map((c) => c.device).filter((key) => key != null),
  );
  if (keys.length === 0) throw new Error("No devices selected");
  const targets = await Device.retrieveTargets(client, keys, spec.kind);
  PlatformDevice.checkFound(keys, targets);
  for (const dev of targets) {
    PlatformDevice.checkConfigured(dev);
    await configureDevice(
      client,
      dev,
      channels.filter((c) => c.device === dev.key),
      spec,
    );
  }
  channels.forEach((c) => {
    const dev = targets.find(({ key }) => key === c.device);
    if (dev != null) c.channel = dev.channels.channels[spec.keyOf(c)];
  });
  return targets[0].rack;
};
