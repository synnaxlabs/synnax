// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel } from "@synnaxlabs/client";
import { Access, Channel } from "@synnaxlabs/pluto";

import { Explorer } from "@/feature/channel/explorer";
import { Channel as PlatformChannel } from "@/platform/channel";
import { Command } from "@/platform/command";

const useVisible = () => Access.useCreateGranted(channel.TYPE_RESOURCE_ID);

const useCreateCalculated = () => {
  const openCreate = PlatformChannel.useCreateModal();
  return () => openCreate({ kind: "calculated" });
};

const useCreateVirtual = () => {
  const openCreate = PlatformChannel.useCreateModal();
  return () => openCreate({ kind: "virtual" });
};

const CreateCommand = Command.create({
  key: "channel_create",
  name: "Create channel",
  aliases: ["new", "tag", "signal"],
  icon: <Channel.CreateIcon />,
  useOnSelect: PlatformChannel.useCreateModal,
  useVisible,
});

const CreateVirtualCommand = Command.create({
  key: "channel_create_virtual",
  name: "Create virtual channel",
  aliases: ["new", "live", "unsaved"],
  icon: <Channel.CreateVirtualIcon />,
  useOnSelect: useCreateVirtual,
  useVisible,
});

const CreateCalculatedCommand = Command.create({
  key: "channel_create_calculated",
  name: "Create calculated channel",
  aliases: ["new", "formula", "derived"],
  icon: <Channel.CreateCalculatedIcon />,
  useOnSelect: useCreateCalculated,
  useVisible,
});

const OpenExplorerCommand = Command.create({
  key: "channel_explorer_open",
  name: "Open channel explorer",
  aliases: ["browse", "manage", "tags"],
  icon: <Channel.ExplorerIcon />,
  useOnSelect: Explorer.useOpenTab,
  useVisible: () => Access.useRetrieveGranted(channel.TYPE_RESOURCE_ID),
});

export const COMMANDS = [
  CreateCommand,
  CreateVirtualCommand,
  CreateCalculatedCommand,
  OpenExplorerCommand,
];
