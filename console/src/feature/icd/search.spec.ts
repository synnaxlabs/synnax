// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";

import { ICD } from "@/feature/icd";
import { describePath } from "@/platform/search/testutil";

describePath({
  type: "icd",
  resourceID: icd.resourceID,
  listItems: ICD.SEARCH_LIST_ITEMS,
  create: async (client, args) => await client.icds.create(args),
});
