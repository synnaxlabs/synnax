// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Log } from "@/feature/log";
import { describeContextMenu } from "@/platform/vis/testutil";

describeContextMenu({
  namespace: "Log",
  noun: "log",
  ContextMenu: Log.ContextMenu,
  create: async (client, project, name) => await client.logs.create({ project, name }),
  retrieve: async (client, key) => await client.logs.retrieve(key),
});
