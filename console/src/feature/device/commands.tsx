// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Access, Rack as PRack } from "@synnaxlabs/pluto";

import { useConnectModal } from "@/feature/device/Connect";
import { FIND_HARDWARE } from "@/feature/device/integrations";
import { Command } from "@/platform/command";
import { Device } from "@/platform/device";
import { Rack } from "@/platform/rack";

const useVisible = () => Access.useCreateGranted(Device.SCOPE_RESOURCE_ID);

const ConnectCommand = Command.create({
  key: "device_connect",
  name: "Connect device",
  aliases: ["add", "hardware", "sensor"],
  icon: <Icon.Device />,
  useOnSelect: useConnectModal,
  useVisible,
});

const createUseConnect = (integration: string) => {
  const useConnect = () => {
    const openConnect = useConnectModal();
    return () => openConnect({ integration });
  };
  return useConnect;
};

const HARDWARE_COMMANDS = FIND_HARDWARE.map(({ key, title, icon, aliases }) =>
  Command.create({
    key: `device_connect_${key}`,
    name: `Connect ${title}`,
    aliases,
    icon,
    useOnSelect: createUseConnect(key),
    useVisible,
  }),
);

export const CONNECT_COMMANDS: Command.Command[] = [
  ConnectCommand,
  ...HARDWARE_COMMANDS,
];

export const CREATE_RACK_COMMAND = Command.create({
  key: "rack_create",
  name: "Create Driver",
  aliases: ["new", "rack"],
  icon: <PRack.CreateIcon />,
  useOnSelect: Rack.useCreateModal,
  useVisible: Rack.useCreateGranted,
});
