// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";

import { Port } from "@/feature/serial/port";
import type { Bus } from "@/platform/bus";
import { ICD } from "@/platform/icd";

/** What the bus task forms need from the serial port module. */
export const DEVICE: Bus.DeviceModule<ReturnType<typeof Port.useConfigured>> = {
  channels: Port.CHANNELS,
  use: Port.useConfigured,
  resourceID: serial.port.resourceID,
  useConnectModal: Port.useConnectModal,
  useNoneSelected: Port.useNoneSelected,
  Select: Port.Select,
  useRedeployDevice: ICD.createUseRedeployDevice("port", Port.useRetrieve),
};
