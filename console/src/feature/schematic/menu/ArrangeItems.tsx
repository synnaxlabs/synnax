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
import { ARRANGE_COMMANDS, type ArrangeCommand } from "@/feature/schematic/commands";

const ALIGN_ACROSS: ArrangeCommand[] = ["alignLeft", "alignCenter", "alignRight"];
const ALIGN_DOWN: ArrangeCommand[] = ["alignTop", "alignMiddle", "alignBottom"];
const SPACE: ArrangeCommand[] = ["spaceAcross", "spaceDown"];
const ROTATE: ArrangeCommand[] = ["rotateRight", "rotateLeft"];
const FLIP: ArrangeCommand[] = ["flipHorizontal", "flipVertical"];
const ORDER: ArrangeCommand[] = [
  "bringToFront",
  "bringForward",
  "sendBackward",
  "sendToBack",
];

// The labels that differ from the name of the command: the submenu already says Align.
const LABELS: Partial<Record<ArrangeCommand, string>> = {
  alignLeft: "Left",
  alignCenter: "Center",
  alignRight: "Right",
  alignTop: "Top",
  alignMiddle: "Middle",
  alignBottom: "Bottom",
};

/**
 * The Align and Arrange submenus in edit mode. Align shows for two symbols when one can
 * move, and adds Space evenly for three that can move. Arrange has Straighten lines for
 * the selected lines and the lines joined to a selected symbol, then Rotate and Flip,
 * then the order of symbols and lines. The symbol that the menu opened on stays still.
 * Each submenu renders nothing on the canvas, or when none of its commands applies.
 */
export const ArrangeItems = (): ReactElement | null => {
  const { editable, target, keys, node } = Schematic.Menu.useContext();
  const nodeTarget = target === "symbol" || target === "symbols" || target === "group";
  const lineTarget = target === "line" || target === "lines";
  const selected = editable && (nodeTarget || lineTarget) ? keys : [];
  const configs = Schematic.useConfigs({ keys: selected });
  const parentOf = Schematic.useParentOf();
  const pinned = Schematic.usePinned();
  const edges = Schematic.useAllEdges();
  const arrange = useCanvasArrange();
  const { movable, alignable, rotatable, flippable, orderable } =
    Schematic.Arrange.targetsOf(selected, configs, parentOf, pinned);
  const space = movable.length >= 3;
  const straighten =
    Schematic.Group.straightenableOf(selected, edges, parentOf, pinned).length > 0;
  const arrangeable = straighten || rotatable || flippable || orderable;
  if (!alignable && !arrangeable) return null;
  const renderItem = (command: ArrangeCommand): ReactElement => {
    const { key, commandName, icon } = ARRANGE_COMMANDS[command];
    return (
      <Menu.Item
        key={command}
        itemKey={command}
        onClick={() => arrange(command, keys, node)}
        shortcut={key}
      >
        {icon}
        {LABELS[command] ?? commandName}
      </Menu.Item>
    );
  };
  return (
    <>
      {alignable && (
        <Menu.Sub itemKey="align" textValue="Align">
          <Menu.SubTrigger>
            <Icon.Align.XCenter />
            Align
          </Menu.SubTrigger>
          <Menu.Dialog aria-label="Align">
            <Menu.Menu gap="small">
              {ALIGN_ACROSS.map(renderItem)}
              <Menu.Divider />
              {ALIGN_DOWN.map(renderItem)}
              <Menu.Divider />
              {space && SPACE.map(renderItem)}
            </Menu.Menu>
          </Menu.Dialog>
        </Menu.Sub>
      )}
      {arrangeable && (
        <Menu.Sub itemKey="arrange" textValue="Arrange">
          <Menu.SubTrigger>
            <Icon.Arrange />
            Arrange
          </Menu.SubTrigger>
          <Menu.Dialog aria-label="Arrange">
            <Menu.Menu gap="small">
              {straighten && (
                <Menu.Item
                  itemKey="straighten"
                  onClick={() => arrange("straighten", keys)}
                >
                  <Icon.Straighten />
                  Straighten lines
                </Menu.Item>
              )}
              <Menu.Divider />
              {rotatable && ROTATE.map(renderItem)}
              {flippable && FLIP.map(renderItem)}
              <Menu.Divider />
              {orderable && ORDER.map(renderItem)}
            </Menu.Menu>
          </Menu.Dialog>
        </Menu.Sub>
      )}
    </>
  );
};
