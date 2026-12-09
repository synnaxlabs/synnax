// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { serial } from "@synnaxlabs/client";

import { Bus } from "@/platform/bus";

/** Keeps the channels of serial task deploys in the reads and writes of the port. */
export const CHANNELS = Bus.createTypedChannelStore<serial.port.Port>({
  retrieve: async (client, key) => await client.serial.ports.retrieve({ key }),
  set: async (client, key, { reads, writes }) => {
    const actions: serial.port.Action[] = [];
    if (reads != null) actions.push(serial.port.set({ path: ["reads"], value: reads }));
    if (writes != null)
      actions.push(serial.port.set({ path: ["writes"], value: writes }));
    await client.serial.ports.dispatch(key, actions);
  },
});
