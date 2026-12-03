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
import { Schematic } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import {
  arrangeableOf,
  straightenableOf,
  TRIGGERS,
  useArrange,
} from "@/feature/schematic/arrange";

interface Entry {
  command: keyof typeof TRIGGERS;
  icon: ReactElement;
  label: string;
}

const ALIGN_ACROSS: Entry[] = [
  { command: "alignLeft", icon: <Icon.Align.Left />, label: "Left" },
  { command: "alignCenter", icon: <Icon.Align.XCenter />, label: "Center" },
  { command: "alignRight", icon: <Icon.Align.Right />, label: "Right" },
];

const ALIGN_DOWN: Entry[] = [
  { command: "alignTop", icon: <Icon.Align.Top />, label: "Top" },
  { command: "alignMiddle", icon: <Icon.Align.YCenter />, label: "Middle" },
  { command: "alignBottom", icon: <Icon.Align.Bottom />, label: "Bottom" },
];

const SPACE: Entry[] = [
  { command: "spaceAcross", icon: <Icon.Distribute.X />, label: "Across" },
  { command: "spaceDown", icon: <Icon.Distribute.Y />, label: "Down" },
];

const ROTATE: Entry[] = [
  { command: "rotateRight", icon: <Icon.RotateGroup.CW />, label: "Rotate right" },
  { command: "rotateLeft", icon: <Icon.RotateGroup.CCW />, label: "Rotate left" },
];

/**
 * The Arrange submenu in edit mode: Align and Space evenly for two and three symbols
 * that can move, Straighten lines for the lines in or leaving the selection, then
 * Rotate. The symbol that the menu opened on stays still. Renders nothing on the
 * canvas, or when no command applies.
 */
export const ArrangeItem = (): ReactElement | null => {
  const { editable, target, keys, node } = Schematic.Menu.useContext();
  const nodeTarget = target === "symbol" || target === "symbols" || target === "group";
  const selected = editable && nodeTarget ? keys : [];
  const configs = Schematic.useConfigs({ keys: selected });
  const parentOf = Schematic.useParentOf();
  const locked = Schematic.useLocked();
  const edges = Schematic.useAllEdges();
  const arrange = useArrange();
  const { movable, rotatable } = arrangeableOf(selected, configs, parentOf, locked);
  const align = movable.length >= 2;
  const space = movable.length >= 3;
  const straighten =
    editable &&
    target !== "canvas" &&
    straightenableOf(keys, edges, parentOf).length > 0;
  if (!align && !straighten && !rotatable) return null;
  const renderEntry = ({ command, icon, label }: Entry): ReactElement => (
    <Menu.Item
      key={command}
      itemKey={command}
      onClick={() => arrange(command, keys, node)}
      triggerIndicator={TRIGGERS[command]}
    >
      {icon}
      {label}
    </Menu.Item>
  );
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
                  {ALIGN_ACROSS.map(renderEntry)}
                  <Menu.Divider />
                  {ALIGN_DOWN.map(renderEntry)}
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
                <Menu.Menu gap="small">{SPACE.map(renderEntry)}</Menu.Menu>
              </Menu.Dialog>
            </Menu.Sub>
          )}
          {straighten && (
            <Menu.Item itemKey="straighten" onClick={() => arrange("straighten", keys)}>
              <Icon.Straighten />
              Straighten lines
            </Menu.Item>
          )}
          <Menu.Divider />
          {rotatable && ROTATE.map(renderEntry)}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
