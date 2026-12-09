// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";

import { Bus as CANBus } from "@/feature/can/bus";
import type { Bus } from "@/platform/bus";

/** What the bus task forms need from the CAN bus module. */
export const DEVICE: Bus.DeviceModule<ReturnType<typeof CANBus.useConfigured>> = {
  channels: CANBus.CHANNELS,
  resourceID: can.bus.resourceID,
  use: CANBus.useConfigured,
  useConnectModal: CANBus.useConnectModal,
  useNoneSelected: CANBus.useNoneSelected,
  Select: CANBus.Select,
};
