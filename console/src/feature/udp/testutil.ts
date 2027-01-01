// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax, udp } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { Socket } from "@/feature/udp/socket";

/** Creates a rack that runs the UDP integration on the live Core. */
export const createRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("udp_rack"),
    integrations: [Socket.INTEGRATION_KEY],
  });

/** Creates a UDP socket on the live Core, on a new rack when rack is absent. */
export const createSocket = async (
  client: Synnax,
  rack?: rack.Key,
): Promise<udp.socket.Socket> =>
  await client.udp.sockets.create({
    rack: rack ?? (await createRack(client)).key,
    name: uniqueName("udp_socket"),
    local: { port: 5032 },
  });
