// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { Video } from "@synnaxlabs/pluto";

import { Vis } from "@/platform/vis";

/** The menu for video views, wherever one shows. */
export const ContextMenu = Vis.createContextMenu({
  type: "video",
  typeName: "Video",
  resourceID: video.resourceID,
  retrieve: async (client, key) => await client.videos.retrieve(key),
  useResultMultiple: Video.useResultMultiple,
  useDelete: Video.useDelete,
});
