// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uniqueName } from "@synnaxlabs/x/testutil";

import { LinePlot } from "@/feature/lineplot";
import { describeContextMenu } from "@/platform/vis/testutil";

describeContextMenu({
  namespace: "LinePlot",
  noun: "line plot",
  ContextMenu: LinePlot.ContextMenu,
  create: async (client, project) =>
    await client.lineplots.create({ project, name: uniqueName("plot") }),
  retrieve: async (client, key) => await client.lineplots.retrieve(key),
});
