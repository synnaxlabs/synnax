// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";
import { Diagram } from "@/vis/diagram";

/**
 * Delete, for a selection in edit mode. Renders nothing otherwise and for a locked
 * selection.
 */
export const DeleteItem = (): ReactElement | null => {
  const { editable, target, locked, remove } = useContext();
  if (!editable || locked || target === "canvas") return null;
  return (
    <Menu.Item
      itemKey="delete"
      onClick={remove}
      triggerIndicator={[Diagram.DELETE_KEYS[0]]}
    >
      <Icon.Delete />
      Delete
    </Menu.Item>
  );
};
