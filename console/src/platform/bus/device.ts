// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, device, rack, Synnax } from "@synnaxlabs/client";
import { deep, type record } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

/** The channels that deploys made for the tasks on a device, which the next reuses. */
export interface Channels {
  read: Task.StoredChannels["read"];
  write: Record<string, channel.Key>;
}

/** The properties of a legacy device that bus tasks run on. */
export interface Properties extends record.Unknown, Channels {}

/** The device of a task as a deploy needs it, with the channels it stores. */
export interface Holder extends Channels {
  key: string;
  name: string;
  rack: rack.Key;
}

/** Reads and writes the channels that the deploys of a make keep on its devices. */
export interface ChannelStore<D> {
  /** Returns the channels that d, as a task form retrieved it, holds. */
  of: (d: D) => Channels;
  /** Retrieves the device with key and its channels. */
  retrieve: (client: Synnax, key: string) => Promise<Holder>;
  /** Writes the channels of holder that a deploy changed from before. */
  store: (client: Synnax, holder: Holder, before: Channels) => Promise<void>;
}

/** Returns the store of the channels that legacy devices keep in their properties. */
export const createDeviceChannels = <
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
>(
  schemas: device.DeviceSchemas<P, Make, Model>,
): ChannelStore<device.Device<P, Make, Model>> => ({
  of: ({ properties: { read, write } }) => ({ read, write }),
  retrieve: async (client, key) => {
    const { name, rack, properties } = await client.devices.retrieve({ key, schemas });
    return { key, name, rack, read: properties.read, write: properties.write };
  },
  store: async (client, { key, read, write }, before) => {
    const { properties } = await client.devices.retrieve({ key, schemas });
    const prior = { ...deep.copy(properties), ...deep.copy(before) };
    await Device.setProperties(
      client,
      { key, properties: { ...properties, read, write } },
      prior,
      schemas,
    );
  },
});

/** The device module of a make whose tasks run on one device. */
export interface DeviceModule<
  D extends Pick<device.Device, "key" | "name" | "configured">,
> {
  /** Reads and writes the channels that deploys keep on the device. */
  channels: ChannelStore<D>;
  use: Device.WrapTaskFormParams<D>["use"];
  resourceID: Device.WrapTaskFormParams<D>["resourceID"];
  useConnectModal: Device.WrapTaskFormParams<D>["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
}
