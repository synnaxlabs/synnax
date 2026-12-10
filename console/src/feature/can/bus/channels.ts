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
export const CHANNELS = Bus.createTypedChannelStore<can.bus.Bus, can.bus.Action>({
  retrieve: async (client, key) => await client.can.buses.retrieve({ key }),
  dispatch: async (client, key, actions) => {
    await client.can.buses.dispatch(key, actions);
  },
  set: can.bus.set,
  remove: can.bus.remove,
});
