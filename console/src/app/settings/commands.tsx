// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { license } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { useDiskSpaceVisible } from "@/app/settings/items";
import {
  DISK_SPACE_SECTION,
  KEYBOARD_SECTION,
  LICENSE_SECTION,
  useOpen,
} from "@/app/settings/tab";
import { Command } from "@/platform/command";

const OpenCommand = Command.create({
  key: "settings_open",
  name: "Open settings",
  aliases: ["preferences", "options", "configure"],
  icon: <Icon.Settings />,
  useOnSelect: useOpen,
});

const useLicenseVisible = (): boolean => Access.useRetrieveGranted(license.RESOURCE_ID);

const useOpenLicense = (): (() => void) => useOpen(LICENSE_SECTION);

const ShowLicenseCommand = Command.create({
  key: "license_info_show",
  name: "Show license info",
  icon: <Icon.License />,
  useVisible: useLicenseVisible,
  useOnSelect: useOpenLicense,
});

const useOpenDiskSpace = (): (() => void) => useOpen(DISK_SPACE_SECTION);

const ShowDiskSpaceCommand = Command.create({
  key: "disk_space_show",
  name: "Show disk space",
  aliases: ["storage", "usage"],
  icon: <Icon.Database />,
  useVisible: useDiskSpaceVisible,
  useOnSelect: useOpenDiskSpace,
});

const useOpenKeyboard = (): (() => void) => useOpen(KEYBOARD_SECTION);

/** Opens the keyboard settings, where a person changes the keys of each command. */
export const OPEN_KEYBOARD_COMMAND = "keyboard_settings_open";

const OpenKeyboardCommand = Command.create({
  key: OPEN_KEYBOARD_COMMAND,
  name: "Change keyboard shortcuts",
  aliases: ["hotkeys", "keybindings", "remap"],
  icon: <Icon.Keyboard.Command />,
  useOnSelect: useOpenKeyboard,
});

export const COMMANDS = [
  OpenCommand,
  OpenKeyboardCommand,
  ShowDiskSpaceCommand,
  ShowLicenseCommand,
];
