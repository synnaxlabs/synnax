// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Table } from "@synnaxlabs/pluto";

import { Command } from "@/platform/command";
import { Table as PlatformTable } from "@/platform/table";

const CELL = "Edit a table and select a cell";

const CreateCommand = Command.create({
  key: "table_create",
  name: "Create table",
  aliases: ["new", "grid"],
  icon: <Table.CreateIcon />,
  useOnSelect: PlatformTable.useCreate,
  useVisible: () => Access.useCreateGranted(table.TYPE_RESOURCE_ID),
});

// A table provides it while cells are selected, so the palette lists it only then.
const EraseCommand = Command.create({
  key: Table.ERASE_COMMAND,
  name: "Erase selected cells",
  aliases: ["clear", "delete", "empty"],
  icon: <Icon.Eraser />,
  keys: ["Delete", "Backspace"],
  job: "Edit",
  requires: CELL,
});

const EditTextCommand = Command.create({
  key: Table.EDIT_TEXT_COMMAND,
  name: "Edit cell text",
  icon: <Icon.Rename />,
  useVisible: Command.useHidden,
  keys: ["Enter", "F2"],
  job: "Edit",
  requires: "Edit a table and select one text cell",
});

const ClearSelectionCommand = Command.create({
  key: Table.CLEAR_SELECTION_COMMAND,
  name: "Clear selection",
  aliases: ["deselect", "unselect"],
  icon: <Icon.ClearSelection />,
  keys: ["Escape"],
  job: "Selection",
  requires: CELL,
});

const SelectAllCommand = Command.create({
  key: Table.SELECT_ALL_COMMAND,
  name: "Select all cells",
  icon: <Icon.Selection />,
  keys: ["Mod+A"],
  job: "Selection",
  requires: "Edit a table",
});

const SelectVariantCommand = Command.create({
  key: Table.SELECT_VARIANT_COMMAND,
  name: "Select cells of the same type",
  aliases: ["similar", "kind"],
  icon: <Icon.Selection />,
  keys: ["Mod+Alt+A"],
  job: "Selection",
  requires: CELL,
});

const BoldCommand = Command.create({
  key: Table.BOLD_COMMAND,
  name: "Make text bold",
  aliases: ["format"],
  icon: <Icon.Text />,
  keys: ["Mod+B"],
  job: "Edit",
  requires: CELL,
});

/**
 * Copy the properties of cells and paste them onto the selection. A table in edit mode
 * provides them, their keys act only while the table has the focus, and the context
 * menu shows their keys.
 */
export const PROPERTIES_COMMANDS = {
  copy: Command.create({
    key: "table_copy_properties",
    name: "Copy cell properties",
    aliases: ["style", "format"],
    icon: <Icon.Copy />,
    keys: ["Mod+Alt+C"],
    job: "Edit",
    requires: CELL,
  }),
  paste: Command.create({
    key: "table_paste_properties",
    name: "Paste cell properties",
    aliases: ["style", "format"],
    icon: <Icon.Paste />,
    keys: ["Mod+Alt+V"],
    job: "Edit",
    requires: CELL,
  }),
};

export const COMMANDS = [
  CreateCommand,
  EraseCommand,
  EditTextCommand,
  SelectAllCommand,
  ClearSelectionCommand,
  SelectVariantCommand,
  BoldCommand,
  ...Object.values(PROPERTIES_COMMANDS),
];
