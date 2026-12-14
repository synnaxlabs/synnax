// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { can, rack, Synnax } from "@synnaxlabs/client";
import { uniqueName } from "@synnaxlabs/x/testutil";

import { INTEGRATION_KEY } from "@/feature/can/bus/types";

/** Creates a rack that runs the CAN integration on the live Core. */
export const createBusRack = async (client: Synnax): Promise<rack.Rack> =>
  await client.racks.create({
    name: uniqueName("can_rack"),
    integrations: [INTEGRATION_KEY],
  });

/** Creates a typed CAN bus on the live Core, with the fields of props. */
export const createBus = async (
  client: Synnax,
  rack: rack.Key,
  props: Partial<can.bus.New> = {},
): Promise<can.bus.Bus> =>
  await client.can.buses.create({
    rack,
    name: uniqueName("can_bus"),
    adapter: { backend: "socketcan", interface: "can0" },
    ...props,
  });
