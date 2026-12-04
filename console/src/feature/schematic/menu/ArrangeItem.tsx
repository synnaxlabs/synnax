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

import { useCanvasArrange } from "@/feature/schematic/arrange";
import { arrangeableOf } from "@/feature/schematic/arrangeOperations";
import { ARRANGE_TRIGGERS } from "@/feature/schematic/triggers";

interface Entry {
  command: keyof typeof ARRANGE_TRIGGERS;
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

const FLIP: Entry[] = [
  {
    command: "flipHorizontal",
    icon: <Icon.Flip.Horizontal />,
    label: "Flip horizontal",
  },
  { command: "flipVertical", icon: <Icon.Flip.Vertical />, label: "Flip vertical" },
];

const ORDER: Entry[] = [
  { command: "bringToFront", icon: <Icon.Order.Front />, label: "Bring to front" },
  { command: "bringForward", icon: <Icon.Order.Forward />, label: "Bring forward" },
  { command: "sendBackward", icon: <Icon.Order.Backward />, label: "Send backward" },
  { command: "sendToBack", icon: <Icon.Order.Back />, label: "Send to back" },
];

/**
 * The Arrange submenu in edit mode: Align for two symbols when one can move, Space
 * evenly for three that can move, Straighten lines for the lines in or leaving the
 * selection, then Rotate and Flip, then the order of symbols and lines. The symbol that
 * the menu opened on stays still. Renders nothing on the canvas, or when no command
 * applies.
 */
export const ArrangeItem = (): ReactElement | null => {
  const { editable, target, keys, node } = Schematic.Menu.useContext();
  const nodeTarget = target === "symbol" || target === "symbols" || target === "group";
  const lineTarget = target === "line" || target === "lines";
  const selected = editable && (nodeTarget || lineTarget) ? keys : [];
  const configs = Schematic.useConfigs({ keys: selected });
  const parentOf = Schematic.useParentOf();
  const pinned = Schematic.usePinned();
  const edges = Schematic.useAllEdges();
  const arrange = useCanvasArrange();
  const { movable, alignable, rotatable, flippable, orderable } = arrangeableOf(
    selected,
    configs,
    parentOf,
    pinned,
  );
  const space = movable.length >= 3;
  const straighten =
    Schematic.Group.straightenableOf(selected, edges, parentOf, pinned).length > 0;
  if (!alignable && !straighten && !rotatable && !flippable && !orderable) return null;
  const renderEntry = ({ command, icon, label }: Entry): ReactElement => (
    <Menu.Item
      key={command}
      itemKey={command}
      onClick={() => arrange(command, keys, node)}
      triggerIndicator={ARRANGE_TRIGGERS[command]}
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
          {alignable && (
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
          {flippable && FLIP.map(renderEntry)}
          <Menu.Divider />
          {orderable && ORDER.map(renderEntry)}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};
