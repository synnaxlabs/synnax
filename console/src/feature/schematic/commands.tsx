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
import { Access, Diagram, Schematic as PSchematic } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";
import { Schematic } from "@/platform/schematic";

const CreateCommand = Command.create({
  key: "schematic_create",
  name: "Create schematic",
  aliases: ["new", "P&ID", "HMI"],
  icon: <PSchematic.CreateIcon />,
  useOnSelect: Schematic.useCreate,
  useVisible: () => Access.useCreateGranted(schematic.TYPE_RESOURCE_ID),
});

/**
 * The commands that move, turn, flip, or reorder the selected symbols. A schematic in
 * edit mode provides them, their keys act only while the canvas has the focus, and the
 * Align and Arrange menus show their keys.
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
    aliases: ["distribute", "horizontal"],
    icon: <Icon.Distribute.X />,
    keys: ["Alt+Shift+H"],
  }),
  spaceDown: Command.create({
    key: "schematic_space_down",
    name: "Space evenly down",
    aliases: ["distribute", "vertical"],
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
    aliases: ["mirror"],
    icon: <Icon.Flip.Horizontal />,
    keys: ["Shift+H"],
  }),
  flipVertical: Command.create({
    key: "schematic_flip_vertical",
    name: "Flip vertical",
    aliases: ["mirror"],
    icon: <Icon.Flip.Vertical />,
    keys: ["Shift+V"],
  }),
  bringToFront: Command.create({
    key: "schematic_bring_to_front",
    name: "Bring to front",
    aliases: ["layer", "order"],
    icon: <Icon.Order.Front />,
    keys: ["]"],
  }),
  bringForward: Command.create({
    key: "schematic_bring_forward",
    name: "Bring forward",
    aliases: ["layer", "order"],
    icon: <Icon.Order.Forward />,
    keys: ["Alt+]"],
  }),
  sendBackward: Command.create({
    key: "schematic_send_backward",
    name: "Send backward",
    aliases: ["layer", "order"],
    icon: <Icon.Order.Backward />,
    keys: ["Alt+["],
  }),
  sendToBack: Command.create({
    key: "schematic_send_to_back",
    name: "Send to back",
    aliases: ["layer", "order"],
    icon: <Icon.Order.Back />,
    keys: ["["],
  }),
};

/** A command of {@link ARRANGE_COMMANDS}. */
export type ArrangeCommand = keyof typeof ARRANGE_COMMANDS;

/**
 * The commands that copy the properties of the one selected element and paste them onto
 * the selection. A schematic in edit mode provides them, their keys act only while the
 * canvas has the focus, and the context menu shows their keys.
 */
export const PROPERTIES_COMMANDS = {
  copy: Command.create({
    key: "schematic_copy_properties",
    name: "Copy properties",
    aliases: ["style", "format"],
    icon: <Icon.Copy />,
    keys: ["Mod+Alt+C"],
  }),
  paste: Command.create({
    key: "schematic_paste_properties",
    name: "Paste properties",
    aliases: ["style", "format"],
    icon: <Icon.Paste />,
    keys: ["Mod+Alt+V"],
  }),
};

/**
 * The commands of a canvas that draws symbols: a schematic, and the symbol editor. The
 * canvas provides each one while it applies, so the palette lists it only then.
 */
export const CANVAS_COMMANDS = [
  Command.create({
    key: Diagram.SELECT_ALL_COMMAND,
    name: "Select all",
    icon: <Icon.Selection />,
    keys: ["Mod+A"],
  }),
  Command.create({
    key: Diagram.SELECT_KIND_COMMAND,
    name: "Select same kind",
    aliases: ["similar", "type"],
    icon: <Icon.Selection />,
    keys: ["Mod+Alt+A"],
  }),
  Command.create({
    key: Diagram.CLEAR_SELECTION_COMMAND,
    name: "Clear selection",
    aliases: ["deselect", "unselect"],
    icon: <Icon.ClearSelection />,
    keys: ["Escape"],
  }),
  Command.create({
    key: Diagram.DUPLICATE_COMMAND,
    name: "Duplicate selection",
    aliases: ["copy", "clone"],
    icon: <Icon.Copy />,
    keys: ["Mod+D"],
  }),
  Command.create({
    key: Diagram.DELETE_COMMAND,
    name: "Delete selection",
    aliases: ["remove", "erase"],
    icon: <Icon.Delete />,
    keys: ["Backspace", "Delete"],
  }),
  Command.create({
    key: Diagram.GROUP_COMMAND,
    name: "Group selection",
    aliases: ["combine"],
    icon: <Icon.Group />,
    keys: ["Mod+G"],
  }),
  Command.create({
    key: Diagram.UNGROUP_COMMAND,
    name: "Ungroup selection",
    aliases: ["split"],
    icon: <Icon.Ungroup />,
    keys: ["Mod+Shift+G"],
  }),
  Command.create({
    key: Diagram.TOGGLE_LOCK_COMMAND,
    name: "Lock or unlock selection",
    aliases: ["toggle", "freeze"],
    icon: <Icon.Lock />,
    keys: ["Mod+Shift+L"],
  }),
  Command.create({
    key: Diagram.TOGGLE_SNAP_COMMAND,
    name: "Turn snapping on or off",
    aliases: ["toggle", "grid"],
    icon: <Icon.Snap />,
    keys: ["Mod+'"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.in,
    name: "Zoom in",
    icon: <Icon.ZoomIn />,
    // Plus is Shift with =, as a browser zooms.
    keys: ["Mod+=", "Mod+Plus"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.out,
    name: "Zoom out",
    icon: <Icon.ZoomOut />,
    keys: ["Mod+-", "Mod+Shift+-"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.fit,
    name: "Zoom to fit",
    aliases: ["center", "show all"],
    icon: <Icon.Expand />,
    keys: ["Shift+1"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.selection,
    name: "Zoom to selection",
    icon: <Icon.ZoomToSelection />,
    keys: ["Shift+2"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.actual,
    name: "Zoom to 100%",
    aliases: ["actual size", "reset"],
    icon: <Icon.Zoom />,
    keys: ["Shift+0"],
  }),
];

export const COMMANDS = [
  CreateCommand,
  ...Object.values(ARRANGE_COMMANDS),
  ...Object.values(PROPERTIES_COMMANDS),
];
