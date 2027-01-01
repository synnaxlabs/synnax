// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";

import { Log } from "@/feature/log";
import { describeOpenTab, describePath } from "@/platform/search/testutil";

describeOpenTab({
  type: "log",
  noun: "log",
  resourceID: log.resourceID,
  listItems: Log.SEARCH_LIST_ITEMS,
});

describePath({
  type: "log",
  resourceID: log.resourceID,
  listItems: Log.SEARCH_LIST_ITEMS,
  create: async (client, args, project) =>
    await client.logs.create({ ...args, project }),
});
