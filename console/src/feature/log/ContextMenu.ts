// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Log } from "@synnaxlabs/pluto";

import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** The menu for logs, wherever a log shows. */
export const ContextMenu = Vis.createContextMenu({
  type: "log",
  typeName: "Log",
  resourceID: log.resourceID,
  retrieve: async (client, key) => await client.logs.retrieve(key),
  useResultMultiple: Log.useResultMultiple,
  useDelete: Log.useDelete,
  remove: Session.Log.remove,
});
