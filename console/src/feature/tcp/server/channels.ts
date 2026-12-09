// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tcp } from "@synnaxlabs/client";

import { Bus } from "@/platform/bus";

/** Keeps the channels of TCP task deploys in the reads and writes of the server. */
export const CHANNELS = Bus.createTypedChannelStore<tcp.server.Server>({
  retrieve: async (client, key) => await client.tcp.servers.retrieve({ key }),
  set: async (client, key, { reads, writes }) => {
    const actions: tcp.server.Action[] = [];
    if (reads != null) actions.push(tcp.server.set({ path: ["reads"], value: reads }));
    if (writes != null)
      actions.push(tcp.server.set({ path: ["writes"], value: writes }));
    await client.tcp.servers.dispatch(key, actions);
  },
});
