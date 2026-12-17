// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device } from "@synnaxlabs/client";

import { Device } from "@/feature/can/device";
import { Bus } from "@/platform/bus";

/** What the bus task forms need from the CAN device module. */
export const DEVICE = {
  channels: Bus.createDeviceChannels(Device.SCHEMAS),
  use: Device.use,
  resourceID: device.resourceID,
  useConnectModal: Device.useConnectModal,
  useNoneSelected: Device.useNoneSelected,
  Select: Device.Select,
};
