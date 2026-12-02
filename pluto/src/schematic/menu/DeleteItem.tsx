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
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import type { ReactElement } from "react";

import { useContext } from "@/schematic/menu/context";

/** The key that deletes the selection, as React Flow binds it. */
export const DELETE_TRIGGER: Triggers.Trigger = ["Backspace"];

/** Delete, for a selection in edit mode. Renders nothing otherwise. */
export const DeleteItem = (): ReactElement | null => {
  const { editable, target, remove } = useContext();
  if (!editable || target === "canvas") return null;
  return (
    <Menu.Item itemKey="delete" onClick={remove} triggerIndicator={DELETE_TRIGGER}>
      <Icon.Delete />
      Delete
    </Menu.Item>
  );
};
