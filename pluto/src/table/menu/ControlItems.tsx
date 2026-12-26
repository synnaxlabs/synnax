// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { useContext } from "@/table/menu/context";
import { Control } from "@/telem/control";

/**
 * The control items of the control cell under the pointer in view mode. Anywhere else,
 * the one item that acts on the whole table.
 */
export const ControlItems = (): ReactElement => {
  const { editable, cells } = useContext();
  const [cell = ""] = editable ? [] : cells;
  const commands = Control.Parts.useRead((s) => s.has(cell));
  return commands === true ? (
    <Control.Menu.PartItems part={cell} />
  ) : (
    <Control.Menu.ToggleItem />
  );
};
