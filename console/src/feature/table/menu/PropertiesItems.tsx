// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Table } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Category } from "@/feature/table/category";
import { PROPERTIES_COMMANDS } from "@/feature/table/commands";
import { useClipboard, usePasteCategories } from "@/feature/table/properties";
import { Vis } from "@/platform/vis";

/**
 * Copy properties for a block of cells, and Paste properties for the categories that
 * change a cell in the selection. Shows in edit mode only.
 */
export const PropertiesItems = (): ReactElement | null => {
  const { editable, cells } = Table.Menu.useContext();
  const selected = editable ? cells : [];
  const rows = Table.useRows();
  const categories = usePasteCategories(selected);
  const { copy, paste } = useClipboard();
  const copyable = Table.blockOf(rows, selected) != null;
  if (!copyable && categories.length === 0) return null;
  return (
    <Vis.PropertiesItems
      commands={PROPERTIES_COMMANDS}
      copyable={copyable}
      categories={categories}
      names={Category.NAMES}
      onCopy={() => copy(selected)}
      onPaste={(c) => paste(selected, c == null ? Category.KEYS : [c])}
    />
  );
};
