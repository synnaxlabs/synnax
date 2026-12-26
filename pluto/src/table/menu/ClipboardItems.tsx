// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { useContext } from "@/table/menu/context";

/** Cut, Copy, and Paste, for a selection in edit mode. Renders nothing otherwise. */
export const ClipboardItems = (): ReactElement | null => {
  const { editable, cells, cut, copy, paste } = useContext();
  if (!editable || cells.length === 0) return null;
  return <Menu.ClipboardItems cut={cut} copy={copy} paste={paste} hasSelection />;
};
