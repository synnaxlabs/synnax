// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { device } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { CONNECT_COMMAND } from "@/feature/mqtt/broker/commands";
import { useConnectModal } from "@/feature/mqtt/device/useConnectModal";
import { FLAGS } from "@/flags";
import { Command } from "@/platform/command";

const ConnectBrokerCommand = Command.create({
  key: "mqtt_connect_broker",
  name: "Connect an MQTT broker",
  icon: <Icon.Logo.MQTT />,
  useOnSelect: useConnectModal,
  useVisible: () => Access.useCreateGranted(device.TYPE_RESOURCE_ID),
});

export const COMMANDS = [
  FLAGS.typedMQTTBrokers ? CONNECT_COMMAND : ConnectBrokerCommand,
];
