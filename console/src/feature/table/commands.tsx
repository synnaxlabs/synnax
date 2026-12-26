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

const CreateCommand = Command.create({
  key: "table_create",
  name: "Create table",
  icon: <Table.CreateIcon />,
  useOnSelect: PlatformTable.useCreate,
  useVisible: () => Access.useCreateGranted(table.TYPE_RESOURCE_ID),
});

// A table provides it while cells are selected, so the palette lists it only then.
const EraseCommand = Command.create({
  key: Table.ERASE_COMMAND,
  name: "Erase selected cells",
  icon: <Icon.Eraser />,
  keys: ["Delete", "Backspace"],
});

const SelectAllCommand = Command.create({
  key: Table.SELECT_ALL_COMMAND,
  name: "Select all cells",
  icon: <Icon.Selection />,
  keys: ["Mod+A"],
});

export const COMMANDS = [CreateCommand, EraseCommand, SelectAllCommand];
