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

import { type Target, useContext } from "@/schematic/menu/context";
import { useLocked } from "@/schematic/queries";
import { Diagram } from "@/vis/diagram";

const NODE_TARGETS = new Set<Target>(["symbol", "symbols", "group"]);

/**
 * Lock, or Unlock for a locked selection, for symbols and groups in edit mode. Unlock
 * all, for the canvas when a symbol or group is locked. Renders nothing otherwise.
 */
export const LockItems = (): ReactElement | null => {
  const { editable, target, locked, toggleLock, unlockAll } = useContext();
  const anyLocked = useLocked().size > 0;
  if (!editable) return null;
  if (target === "canvas") {
    if (!anyLocked) return null;
    return (
      <Menu.Item itemKey="unlockAll" onClick={unlockAll}>
        <Icon.Unlock />
        Unlock all
      </Menu.Item>
    );
  }
  if (!NODE_TARGETS.has(target)) return null;
  return (
    <Menu.Item
      itemKey="lock"
      onClick={toggleLock}
      triggerIndicator={Diagram.LOCK_TRIGGER}
    >
      {locked ? <Icon.Unlock /> : <Icon.Lock />}
      {locked ? "Unlock" : "Lock"}
    </Menu.Item>
  );
};
