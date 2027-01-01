// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { useConnectModal } from "@/feature/logix/controller/Connect";
import { Command } from "@/platform/command";

const ConnectCommand = Command.create({
  key: "logix_connect_controller",
  name: "Connect Allen-Bradley controller",
  aliases: ["PLC", "Rockwell", "Logix"],
  icon: <Icon.Logo.Rockwell />,
  useOnSelect: useConnectModal,
  useVisible: () => Access.useCreateGranted(logix.controller.TYPE_RESOURCE_ID),
});

export const COMMANDS = [ConnectCommand];
