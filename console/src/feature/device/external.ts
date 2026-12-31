// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { CAN } from "@/feature/can";
import { CONNECT_COMMANDS, CREATE_RACK_COMMAND } from "@/feature/device/commands";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { OPCUA } from "@/feature/opcua";
import { RTSP } from "@/feature/rtsp";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { WebSocket } from "@/feature/websocket";
import type { Command } from "@/platform/command";

export * from "@/feature/device/ChangeSourceProvider";
export * from "@/feature/device/Connect";
export { INTEGRATIONS } from "@/feature/device/integrations";
export * from "@/feature/device/Toolbar";
export * from "@/platform/device/external";

export const COMMANDS: Command.Command[] = [
  ...CONNECT_COMMANDS,
  CREATE_RACK_COMMAND,
  ...HTTP.Server.COMMANDS,
  Kafka.Cluster.CONNECT_COMMAND,
  ...Logix.Controller.COMMANDS,
  ...Modbus.Server.COMMANDS,
  MQTT.Broker.CONNECT_COMMAND,
  ...OPCUA.Server.COMMANDS,
  ...RTSP.Camera.COMMANDS,
  Sift.Environment.CONNECT_COMMAND,
  ...Serial.Port.COMMANDS,
  ...TCP.Server.COMMANDS,
  ...UDP.Socket.COMMANDS,
  ...WebSocket.Server.COMMANDS,
  ...CAN.Bus.COMMANDS,
];
