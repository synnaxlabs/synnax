// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { showData, showLogs } from "@/feature/embedded/supervisor";
import { useConnectModal } from "@/feature/embedded/useConnectModal";
import { useDiagnosticsModal } from "@/feature/embedded/useDiagnosticsModal";
import { useReset } from "@/feature/embedded/useReset";
import { useRestart } from "@/feature/embedded/useRestart";
import { useReveal } from "@/feature/embedded/useReveal";
import { Command } from "@/platform/command";
import { Session } from "@/session";

const OpenDiagnosticsCommand = Command.create({
  key: "core_open_diagnostics",
  name: "Open diagnostics",
  aliases: ["health", "troubleshoot"],
  icon: <Icon.Hardware />,
  useOnSelect: useDiagnosticsModal,
});

const ConnectCommand = Command.create({
  key: "core_connect_from_code",
  name: "Connect from code",
  aliases: ["API", "client", "script"],
  icon: <Icon.Code />,
  useOnSelect: useConnectModal,
});

const RestartCommand = Command.create({
  key: "core_restart",
  name: "Restart Synnax",
  aliases: ["reboot", "relaunch"],
  icon: <Icon.Refresh />,
  useOnSelect: useRestart,
});

const ShowLogsCommand = Command.create({
  key: "core_show_logs",
  name: "Show logs",
  aliases: ["errors", "debug"],
  icon: <Icon.Log />,
  useOnSelect: () => useReveal(showLogs, "Failed to show logs"),
});

const ShowDataCommand = Command.create({
  key: "core_show_data_folder",
  name: "Show data folder",
  aliases: ["directory", "location"],
  icon: <Icon.Explore />,
  useOnSelect: () => useReveal(showData, "Failed to show data folder"),
});

const EraseDataCommand = Command.create({
  key: "core_erase_all_data",
  name: "Erase all data",
  aliases: ["reset", "wipe"],
  icon: <Icon.Delete />,
  useOnSelect: useReset,
  useVisible: () => Session.Runtime.isMainWindow(),
});

export const COMMANDS = [
  OpenDiagnosticsCommand,
  ConnectCommand,
  RestartCommand,
  ShowLogsCommand,
  ShowDataCommand,
  EraseDataCommand,
];
