// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can } from "@synnaxlabs/client";

import { Bus } from "@/platform/bus";

/** Keeps the channels of CAN task deploys in the reads and writes of the bus. */
export const CHANNELS = Bus.createTypedChannelStore<can.bus.Bus>({
  retrieve: async (client, key) => await client.can.buses.retrieve({ key }),
  set: async (client, key, { reads, writes }) => {
    const actions: can.bus.Action[] = [];
    if (reads != null) actions.push(can.bus.set({ path: ["reads"], value: reads }));
    if (writes != null) actions.push(can.bus.set({ path: ["writes"], value: writes }));
    await client.can.buses.dispatch(key, actions);
  },
});
