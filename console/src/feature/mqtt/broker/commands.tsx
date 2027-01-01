// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mqtt } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Access } from "@synnaxlabs/pluto";

import { useConnectModal } from "@/feature/mqtt/broker/Connect";
import { Command } from "@/platform/command";

/** Opens the connect modal of a typed MQTT broker. */
export const CONNECT_COMMAND = Command.create({
  key: "mqtt_connect_broker",
  name: "Connect an MQTT broker",
  icon: <Icon.Logo.MQTT />,
  useOnSelect: useConnectModal,
  useVisible: () => Access.useCreateGranted(mqtt.broker.TYPE_RESOURCE_ID),
});
