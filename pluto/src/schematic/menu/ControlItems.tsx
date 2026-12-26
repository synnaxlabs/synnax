// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { Control } from "@/telem/control";

/**
 * The control items of the symbol under the pointer. Anywhere else, the one item that
 * acts on the whole schematic.
 */
export const ControlItems = (): ReactElement | null => {
  const { editable, target, keys } = useContext();
  if (editable || target !== "symbol") return <Control.Menu.ToggleItem />;
  return <Control.Menu.PartItems part={keys[0]} />;
};
