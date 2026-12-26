// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { Store } from "@synnaxlabs/lyra/store";

/** Droppable holds whether the table can take the current drag. */
export const [Droppable, useDroppable] = context.create<boolean>({
  defaultValue: false,
  displayName: "Table.Droppable",
});

/** DragOver holds the key of the cell under a drag that the table can drop. */
export const DragOver = Store.createMembership("Table.DragOver");
