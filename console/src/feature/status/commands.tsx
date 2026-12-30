// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { Access } from "@synnaxlabs/pluto";

import { Explorer } from "@/feature/status/explorer";
import { Command } from "@/platform/command";
import { Status as PlatformStatus } from "@/platform/status";

const CreateCommand = Command.create({
  key: "status_create",
  name: "Create status",
  aliases: ["new"],
  icon: <Status.CreateIcon />,
  useOnSelect: PlatformStatus.useCreateModal,
  useVisible: () => Access.useCreateGranted(status.TYPE_RESOURCE_ID),
});

const OpenExplorerCommand = Command.create({
  key: "status_explorer_open",
  name: "Open status explorer",
  aliases: ["browse", "alarms", "alerts"],
  icon: <Status.ExplorerIcon />,
  useOnSelect: Explorer.useOpenTab,
  useVisible: () => Access.useRetrieveGranted(status.TYPE_RESOURCE_ID),
});

export const COMMANDS = [CreateCommand, OpenExplorerCommand];
