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
import { Bus } from "@/platform/bus";

/** The socket of a task form. A socket holds its whole address, so it is configured. */
export interface View extends udp.socket.Socket {
  configured: true;
}

const useView = (query: { key: udp.socket.Key }): View => ({
  ...Socket.use(query),
  configured: true,
});

/** Reads and writes the channels that deploys keep on a socket. */
export const CHANNELS = Bus.createRecordChannels<udp.socket.Socket>({
  retrieve: async (client, key) => await client.udp.sockets.retrieve({ key }),
  set: async (client, key, { reads, writes }) => {
    const actions: udp.socket.Action[] = [];
    if (reads != null) actions.push(udp.socket.set({ path: ["reads"], value: reads }));
    if (writes != null)
      actions.push(udp.socket.set({ path: ["writes"], value: writes }));
    await client.udp.sockets.dispatch(key, actions);
  },
});

/** What the bus task forms need from the UDP socket module. */
export const DEVICE: Bus.DeviceModule<View> = {
  channels: CHANNELS,
  use: useView,
  useConnectModal: Socket.useConnectModal,
  useNoneSelected: Socket.useNoneSelected,
  Select: Socket.Select,
};
