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
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useArrange } from "@/feature/schematic/toolbar/arrange";

/** The keys of the arrange actions. The canvas binds them, and the menu shows them. */
export const TRIGGERS = {
  rotateRight: ["R"],
  rotateLeft: ["Shift", "R"],
  alignLeft: ["Alt", "A"],
  alignCenter: ["Alt", "H"],
  alignRight: ["Alt", "D"],
  alignTop: ["Alt", "W"],
  alignMiddle: ["Alt", "V"],
  alignBottom: ["Alt", "S"],
  spaceAcross: ["Alt", "Shift", "H"],
  spaceDown: ["Alt", "Shift", "V"],
} satisfies Record<string, Triggers.Trigger>;

/**
 * The Arrange submenu for symbols and groups in edit mode: Align and Space evenly for
 * two and three symbols that can move, then Rotate. Renders nothing for other targets,
 * or when no action applies.
 */
export const Arrange = (): ReactElement | null => {
  const { editable, target, keys } = Schematic.Menu.useContext();
  const nodeTarget = target === "symbol" || target === "symbols" || target === "group";
  const a = useArrange(editable && nodeTarget ? keys : []);
  const align = a.movable.length >= 2;
  const space = a.movable.length >= 3;
  if (!align && !a.rotatable) return null;
  return (
    <Menu.Sub itemKey="arrange" textValue="Arrange">
      <Menu.SubTrigger>
        <Icon.Align.Left />
        Arrange
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Arrange">
        <Menu.Menu gap="small">
          {align && (
            <Menu.Sub itemKey="align" textValue="Align">
              <Menu.SubTrigger>
                <Icon.Align.XCenter />
                Align
              </Menu.SubTrigger>
              <Menu.Dialog aria-label="Align">
                <Menu.Menu gap="small">
                  <Menu.Item
                    itemKey="alignLeft"
                    onClick={() => a.handleAlignToLocation("left")}
                    triggerIndicator={TRIGGERS.alignLeft}
                  >
                    <Icon.Align.Left />
                    Left
                  </Menu.Item>
                  <Menu.Item
                    itemKey="alignCenter"
                    onClick={() => a.handleAlignAlongDirection("y")}
                    triggerIndicator={TRIGGERS.alignCenter}
                  >
                    <Icon.Align.XCenter />
                    Center
                  </Menu.Item>
                  <Menu.Item
                    itemKey="alignRight"
                    onClick={() => a.handleAlignToLocation("right")}
                    triggerIndicator={TRIGGERS.alignRight}
                  >
                    <Icon.Align.Right />
                    Right
                  </Menu.Item>
                  <Menu.Divider />
                  <Menu.Item
                    itemKey="alignTop"
                    onClick={() => a.handleAlignToLocation("top")}
                    triggerIndicator={TRIGGERS.alignTop}
                  >
                    <Icon.Align.Top />
                    Top
                  </Menu.Item>
                  <Menu.Item
                    itemKey="alignMiddle"
                    onClick={() => a.handleAlignAlongDirection("x")}
                    triggerIndicator={TRIGGERS.alignMiddle}
                  >
                    <Icon.Align.YCenter />
                    Middle
                  </Menu.Item>
                  <Menu.Item
                    itemKey="alignBottom"
                    onClick={() => a.handleAlignToLocation("bottom")}
                    triggerIndicator={TRIGGERS.alignBottom}
                  >
                    <Icon.Align.Bottom />
                    Bottom
                  </Menu.Item>
                </Menu.Menu>
              </Menu.Dialog>
            </Menu.Sub>
          )}
          {space && (
            <Menu.Sub itemKey="space" textValue="Space evenly">
              <Menu.SubTrigger>
                <Icon.Distribute.X />
                Space evenly
              </Menu.SubTrigger>
              <Menu.Dialog aria-label="Space evenly">
                <Menu.Menu gap="small">
                  <Menu.Item
                    itemKey="spaceAcross"
                    onClick={() => a.handleDistribute("x")}
                    triggerIndicator={TRIGGERS.spaceAcross}
                  >
                    <Icon.Distribute.X />
                    Across
                  </Menu.Item>
                  <Menu.Item
                    itemKey="spaceDown"
                    onClick={() => a.handleDistribute("y")}
                    triggerIndicator={TRIGGERS.spaceDown}
                  >
                    <Icon.Distribute.Y />
                    Down
                  </Menu.Item>
                </Menu.Menu>
              </Menu.Dialog>
            </Menu.Sub>
          )}
          <Menu.Divider />
          {a.rotatable && (
            <>
              <Menu.Item
                itemKey="rotateRight"
                onClick={() => a.handleRotate("clockwise")}
                triggerIndicator={TRIGGERS.rotateRight}
              >
                <Icon.RotateGroup.CW />
                Rotate right
              </Menu.Item>
              <Menu.Item
                itemKey="rotateLeft"
                onClick={() => a.handleRotate("counterclockwise")}
                triggerIndicator={TRIGGERS.rotateLeft}
              >
                <Icon.RotateGroup.CCW />
                Rotate left
              </Menu.Item>
            </>
          )}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
