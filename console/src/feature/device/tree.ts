// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack, Synnax } from "@synnaxlabs/client";

import { Tree } from "@/platform/tree";

/** Lists the top level of the device tree: its groups and the racks in no group. */
export const listTreeRoot = (client: Synnax): Tree.Source[] => [
  Tree.createSource(
    client.groups,
    { scope: "device", nested: false },
    Tree.toResource("group"),
  ),
  Tree.createSource(client.racks, { where: { grouped: false } }, (r: rack.Rack) =>
    Tree.toResource("rack")(r.payload),
  ),
];
