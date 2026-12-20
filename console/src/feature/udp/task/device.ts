// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { udp } from "@synnaxlabs/client";

import { Socket } from "@/feature/udp/socket";
import type { Bus } from "@/platform/bus";
import { ICD } from "@/platform/icd";

/** The socket of a task form. A socket holds its whole address, so it is configured. */
export interface View extends udp.socket.Socket {
  configured: true;
}

const useView = (query: { key: udp.socket.Key }): View => ({
  ...Socket.use(query),
  configured: true,
});

/** What the bus task forms need from the UDP socket module. */
export const DEVICE: Bus.DeviceModule<View> = {
  channels: Socket.CHANNELS,
  use: useView,
  resourceID: udp.socket.resourceID,
  useConnectModal: Socket.useConnectModal,
  useNoneSelected: Socket.useNoneSelected,
  Select: Socket.Select,
  useRedeployDevice: ICD.createUseRedeployDevice("socket", Socket.useRetrieve),
};
