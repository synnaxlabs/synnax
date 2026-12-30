// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Command } from "@/platform/command";
import { Core } from "@/platform/core";

const LogoutCommand = Command.create({
  key: "core_log_out",
  name: "Log out",
  aliases: ["sign out", "logout", "disconnect"],
  icon: <Icon.Logout />,
  useVisible: () => true,
  useOnSelect: Core.useLogOut,
});

export const COMMANDS = [LogoutCommand];
