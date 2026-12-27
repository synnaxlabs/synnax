// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import type { record } from "@synnaxlabs/x";

/**
 * Menu.useContextMenu for the items of the enclosing select frame. A menu that opens
 * over a selected item acts on every selected item, those that the list does not draw
 * included.
 */
export const useSelection = <K extends record.Key>(): Menu.UseContextMenuReturn => {
  const { getState } = Select.useContext<K>();
  const { getData } = List.useUtilContext<K>();
  // In the order of the list. A selected item that a search hides comes last.
  const getSelected = (): string[] => {
    const { value } = getState();
    const selected = new Set(Array.isArray(value) ? value : []);
    const listed = getData().filter((key) => selected.delete(key));
    return [...listed, ...selected].map(String);
  };
  return Menu.useContextMenu({ getSelected });
};
