// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Schematic as PSchematic } from "@synnaxlabs/pluto";

import { Symbol } from "@/feature/schematic/symbol";
import { Command } from "@/platform/command";
import { Schematic } from "@/platform/schematic";

const CreateCommand = Command.create({
  key: "create_schematic",
  name: "Create schematic",
  icon: <PSchematic.CreateIcon />,
  useOnSelect: Schematic.useCreate,
  useVisible: () => Access.useCreateGranted(schematic.TYPE_RESOURCE_ID),
});

/**
 * The commands that move, turn, flip, or reorder the selected symbols. A schematic in
 * edit mode provides them, their keys act only while the canvas has the focus, and the
 * Arrange menu shows their keys.
 */
export const ARRANGE_COMMANDS = {
  alignLeft: Command.create({
    key: "schematic_align_left",
    name: "Align left",
    icon: <Icon.Align.Left />,
    keys: ["Alt+A"],
  }),
  alignCenter: Command.create({
    key: "schematic_align_center",
    name: "Align center",
    icon: <Icon.Align.XCenter />,
    keys: ["Alt+H"],
  }),
  alignRight: Command.create({
    key: "schematic_align_right",
    name: "Align right",
    icon: <Icon.Align.Right />,
    keys: ["Alt+D"],
  }),
  alignTop: Command.create({
    key: "schematic_align_top",
    name: "Align top",
    icon: <Icon.Align.Top />,
    keys: ["Alt+W"],
  }),
  alignMiddle: Command.create({
    key: "schematic_align_middle",
    name: "Align middle",
    icon: <Icon.Align.YCenter />,
    keys: ["Alt+V"],
  }),
  alignBottom: Command.create({
    key: "schematic_align_bottom",
    name: "Align bottom",
    icon: <Icon.Align.Bottom />,
    keys: ["Alt+S"],
  }),
  spaceAcross: Command.create({
    key: "schematic_space_across",
    name: "Space evenly across",
    icon: <Icon.Distribute.X />,
    keys: ["Alt+Shift+H"],
  }),
  spaceDown: Command.create({
    key: "schematic_space_down",
    name: "Space evenly down",
    icon: <Icon.Distribute.Y />,
    keys: ["Alt+Shift+V"],
  }),
  rotateRight: Command.create({
    key: "schematic_rotate_right",
    name: "Rotate right",
    icon: <Icon.RotateGroup.CW />,
    keys: ["R"],
  }),
  rotateLeft: Command.create({
    key: "schematic_rotate_left",
    name: "Rotate left",
    icon: <Icon.RotateGroup.CCW />,
    keys: ["Shift+R"],
  }),
  flipHorizontal: Command.create({
    key: "schematic_flip_horizontal",
    name: "Flip horizontal",
    icon: <Icon.Flip.Horizontal />,
    keys: ["Shift+H"],
  }),
  flipVertical: Command.create({
    key: "schematic_flip_vertical",
    name: "Flip vertical",
    icon: <Icon.Flip.Vertical />,
    keys: ["Shift+V"],
  }),
  bringToFront: Command.create({
    key: "schematic_bring_to_front",
    name: "Bring to front",
    icon: <Icon.Order.Front />,
    keys: ["]"],
  }),
  bringForward: Command.create({
    key: "schematic_bring_forward",
    name: "Bring forward",
    icon: <Icon.Order.Forward />,
    keys: ["Alt+]"],
  }),
  sendBackward: Command.create({
    key: "schematic_send_backward",
    name: "Send backward",
    icon: <Icon.Order.Backward />,
    keys: ["Alt+["],
  }),
  sendToBack: Command.create({
    key: "schematic_send_to_back",
    name: "Send to back",
    icon: <Icon.Order.Back />,
    keys: ["["],
  }),
};

/**
 * The commands that copy the properties of the one selected element and paste them onto
 * the selection. A schematic in edit mode provides them, their keys act only while the
 * canvas has the focus, and the context menu shows their keys.
 */
export const PROPERTIES_COMMANDS = {
  copy: Command.create({
    key: "schematic_copy_properties",
    name: "Copy properties",
    icon: <Icon.Copy />,
    keys: ["Mod+Alt+C"],
  }),
  paste: Command.create({
    key: "schematic_paste_properties",
    name: "Paste properties",
    icon: <Icon.Paste />,
    keys: ["Mod+Alt+V"],
  }),
};

/**
 * Takes control of the active schematic, or releases it. The control button of the
 * schematic runs it, so it acts only where that button shows. It has no default key,
 * as it can take control of hardware from another operator.
 */
export const TOGGLE_CONTROL_COMMAND = Command.create({
  key: "schematic_toggle_control",
  name: "Take or release control",
  icon: <Icon.Circle />,
});

export const COMMANDS = [
  CreateCommand,
  TOGGLE_CONTROL_COMMAND,
  ...Object.values(ARRANGE_COMMANDS),
  ...Object.values(PROPERTIES_COMMANDS),
  ...Symbol.Edit.COMMANDS,
];
