// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Channel } from "@/feature/channel";
import { describeOpenExplorerTab } from "@/platform/panel/testutil";

describeOpenExplorerTab("Channel.useOpenExplorer", {
  tabType: Channel.EXPLORER_TAB_TYPE,
  useOpenTab: Channel.useOpenExplorer,
});
