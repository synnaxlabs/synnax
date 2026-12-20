// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, rack, Synnax } from "@synnaxlabs/client";
import type { FC } from "react";

import type { Device } from "@/platform/device";
import type { ICD } from "@/platform/icd";
import type { Task } from "@/platform/task";

/** The channels that deploys made for the tasks on a device, which the next reuses. */
export interface Channels {
  read: Task.StoredChannels["read"];
  write: Record<string, channel.Key>;
}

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

/** The device module of a make whose tasks run on one device. */
export interface DeviceModule<
  D extends { key: string; name: string; configured: boolean },
> {
  /** Reads and writes the channels that deploys keep on the device. */
  channels: ChannelStore<D>;
  use: Device.WrapTaskFormParams<D>["use"];
  resourceID: Device.WrapTaskFormParams<D>["resourceID"];
  useConnectModal: Device.WrapTaskFormParams<D>["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
  /** Returns the device of the task form for the tooltip of Redeploy. */
  useRedeployDevice: () => ICD.RedeployDevice | undefined;
}
