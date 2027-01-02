// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";

import { Video } from "@/feature/video";
import { describeOpenTab, describePath } from "@/platform/search/testutil";

describeOpenTab({
  type: "video",
  noun: "video",
  resourceID: video.resourceID,
  listItems: Video.SEARCH_LIST_ITEMS,
});

describePath({
  type: "video",
  resourceID: video.resourceID,
  listItems: Video.SEARCH_LIST_ITEMS,
  create: async (client, args, project) =>
    await client.videos.create({ ...args, project }),
});
