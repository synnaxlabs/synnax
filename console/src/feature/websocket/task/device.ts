// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { websocket } from "@synnaxlabs/client";

import { Server } from "@/feature/websocket/server";
import type { Bus } from "@/platform/bus";
import { ICD } from "@/platform/icd";

/** What the bus task forms need from the WebSocket server module. */
export const DEVICE: Bus.DeviceModule<ReturnType<typeof Server.useConfigured>> = {
  channels: Server.CHANNELS,
  use: Server.useConfigured,
  resourceID: websocket.server.resourceID,
  useConnectModal: Server.useConnectModal,
  useNoneSelected: Server.useNoneSelected,
  Select: Server.Select,
  useRedeployDevice: ICD.createUseRedeployDevice("server", Server.useRetrieve),
};
