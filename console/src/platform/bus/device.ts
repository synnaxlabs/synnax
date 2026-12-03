// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, device } from "@synnaxlabs/client";
import type { record } from "@synnaxlabs/x";
import type { FC } from "react";
import type { z } from "zod";

import type { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

/** The properties of a device that bus tasks run on. */
export interface Properties extends record.Unknown {
  read: Task.StoredChannels["read"];
  write: Record<string, channel.Key>;
}

/** The device module of a make whose tasks run on one device. */
export interface DeviceModule<
  P extends z.ZodType<Properties>,
  Make extends z.ZodType<string>,
  Model extends z.ZodType<string>,
> {
  SCHEMAS: device.DeviceSchemas<P, Make, Model>;
  use: Device.WrapTaskFormParams<device.Device<P, Make, Model>>["use"];
  useConnectModal: Device.WrapTaskFormParams<
    device.Device<P, Make, Model>
  >["useConfigure"];
  useNoneSelected: () => Device.NoneSelectedParams;
  Select: FC;
}
