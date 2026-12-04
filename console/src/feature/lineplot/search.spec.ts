// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { lineplot } from "@synnaxlabs/client";

import { LinePlot } from "@/feature/lineplot";
import { describeOpenTab } from "@/platform/search/testutil";

describeOpenTab({
  type: "lineplot",
  noun: "plot",
  resourceID: lineplot.resourceID,
  listItems: LinePlot.SEARCH_LIST_ITEMS,
});
