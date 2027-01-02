// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger } from "@synnaxlabs/client";
import { Access, Ranger } from "@synnaxlabs/pluto";

import { Explorer } from "@/feature/range/explorer";
import { Command } from "@/platform/command";
import { Range } from "@/platform/range";

const CreateCommand = Command.create({
  key: "range_create",
  name: "Create range",
  aliases: ["new"],
  icon: <Ranger.CreateIcon />,
  useOnSelect: Range.useCreateModal,
  useVisible: () => Access.useCreateGranted(ranger.TYPE_RESOURCE_ID),
});

const OpenExplorerCommand = Command.create({
  key: "range_explorer_open",
  name: "Open range explorer",
  aliases: ["browse", "manage"],
  icon: <Ranger.ExplorerIcon />,
  useOnSelect: Explorer.useOpenTab,
  useVisible: () => Access.useRetrieveGranted(ranger.TYPE_RESOURCE_ID),
});

export const COMMANDS = [CreateCommand, OpenExplorerCommand];
