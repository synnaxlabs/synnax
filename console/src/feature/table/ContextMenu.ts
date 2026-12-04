// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Table } from "@synnaxlabs/pluto";

import { Vis } from "@/platform/vis";
import { Session } from "@/session";

/** The menu for tables, wherever a table shows. */
export const ContextMenu = Vis.createContextMenu({
  type: "table",
  typeName: "Table",
  resourceID: table.resourceID,
  retrieve: async (client, key) => await client.tables.retrieve(key),
  useResultMultiple: Table.useResultMultiple,
  useDelete: Table.useDelete,
  remove: Session.Table.remove,
});
