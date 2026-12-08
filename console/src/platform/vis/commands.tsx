// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Diagram } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";

// The commands of schematics and Arc graphs. The diagram provides each one while it
// applies, so the palette lists it only then.
export const DIAGRAM_COMMANDS = [
  Command.create({
    key: Diagram.SELECT_ALL_COMMAND,
    name: "Select all",
    icon: <Icon.Selection />,
    keys: ["Mod+A"],
  }),
  Command.create({
    key: Diagram.SELECT_KIND_COMMAND,
    name: "Select same kind",
    icon: <Icon.Selection />,
    keys: ["Mod+Alt+A"],
  }),
  Command.create({
    key: Diagram.CLEAR_SELECTION_COMMAND,
    name: "Clear selection",
    icon: <Icon.Close />,
    keys: ["Escape"],
  }),
  Command.create({
    key: Diagram.DUPLICATE_COMMAND,
    name: "Duplicate selection",
    icon: <Icon.Copy />,
    keys: ["Mod+D"],
  }),
  Command.create({
    key: Diagram.DELETE_COMMAND,
    name: "Delete selection",
    icon: <Icon.Delete />,
    keys: ["Backspace", "Delete"],
  }),
  Command.create({
    key: Diagram.GROUP_COMMAND,
    name: "Group selection",
    icon: <Icon.Group />,
    keys: ["Mod+G"],
  }),
  Command.create({
    key: Diagram.UNGROUP_COMMAND,
    name: "Ungroup selection",
    icon: <Icon.Ungroup />,
    keys: ["Mod+Shift+G"],
  }),
  Command.create({
    key: Diagram.TOGGLE_LOCK_COMMAND,
    name: "Lock or unlock selection",
    icon: <Icon.Lock />,
    keys: ["Mod+Shift+L"],
  }),
  Command.create({
    key: Diagram.TOGGLE_SNAP_COMMAND,
    name: "Turn snapping on or off",
    icon: <Icon.Snap />,
    keys: ["Mod+'"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.in,
    name: "Zoom in",
    icon: <Icon.Add />,
    // Plus is Shift with =, as a browser zooms.
    keys: ["Mod+=", "Mod+Plus"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.out,
    name: "Zoom out",
    icon: <Icon.Subtract />,
    keys: ["Mod+-", "Mod+Shift+-"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.fit,
    name: "Zoom to fit",
    icon: <Icon.Expand />,
    keys: ["Shift+1"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.selection,
    name: "Zoom to selection",
    icon: <Icon.Selection />,
    keys: ["Shift+2"],
  }),
  Command.create({
    key: Diagram.ZOOM_COMMANDS.actual,
    name: "Zoom to 100%",
    icon: <Icon.Zoom />,
    keys: ["Shift+0"],
  }),
];
