// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";

import { Schematic } from "@/feature/schematic";
import { describeOpenTab, describePath } from "@/platform/search/testutil";

describeOpenTab({
  type: "schematic",
  noun: "schematic",
  resourceID: schematic.resourceID,
  listItems: Schematic.SEARCH_LIST_ITEMS,
});

describePath({
  type: "schematic",
  resourceID: schematic.resourceID,
  listItems: Schematic.SEARCH_LIST_ITEMS,
  create: async (client, args, project) =>
    await client.schematics.create({ ...args, project }),
});
