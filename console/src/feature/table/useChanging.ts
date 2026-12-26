// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Table } from "@synnaxlabs/pluto";

import { Session } from "@/session";

/**
 * @returns whether a click on a cell type changes the selected cells to it. A table has
 * no cell to add, so that is while the cell types are open and a selected cell exists.
 */
export const useChanging = (): boolean => {
  const tab = Session.Table.useSelectToolbarTab();
  const cellKeys = Session.Table.useSelectSelectedCellKeys();
  const cells = Table.useCells({ cellKeys });
  return tab === "cells" && cells.size > 0;
};
