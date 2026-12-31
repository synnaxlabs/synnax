// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ComponentType } from "react";

import { CAN } from "@/feature/can";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { RTSP } from "@/feature/rtsp";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { WebSocket } from "@/feature/websocket";
import type { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

/**
 * The menu items of an integration. Its rack items call its tasks, whose forms use its
 * descriptor, so the descriptor cannot hold them.
 */
interface Menus {
  /** The items it adds to the context menu of a rack whose Driver runs it. */
  RackMenuItems?: ComponentType<Device.RackMenuItemsProps>;
}

export interface Network extends Device.Network, Menus {}

/** Hardware that the connect picker finds, configures, and creates tasks for. */
export interface Findable extends Device.Hardware {
  /** Other words that find the command that connects it. */
  aliases?: string[];
  useCreateRead: Task.UseCreate;
  /** Creates a write task, for an integration whose devices can have outputs. */
  useCreateWrite?: Task.UseCreate;
}

export interface Hardware extends Device.Hardware, Menus {}

export type Integration = Network | Hardware;

export const NETWORK: Network[] = [
  { ...OPCUA.Server.NETWORK, RackMenuItems: OPCUA.Device.RackMenuItems },
  Modbus.Server.NETWORK,
  Logix.Controller.NETWORK,
  HTTP.Server.NETWORK,
  Kafka.Cluster.NETWORK,
  MQTT.Broker.NETWORK,
  RTSP.Camera.NETWORK,
  Sift.Environment.NETWORK,
  Serial.Port.NETWORK,
  TCP.Server.NETWORK,
  UDP.Socket.NETWORK,
  WebSocket.Server.NETWORK,
  CAN.Bus.NETWORK,
];

const NI_HARDWARE: Hardware = {
  ...NI.Device.HARDWARE,
  RackMenuItems: NI.RackMenuItems,
};

const ETHERCAT_HARDWARE: Findable = {
  ...EtherCAT.Device.HARDWARE,
  useCreateRead: EtherCAT.Task.useCreateRead,
  useCreateWrite: EtherCAT.Task.useCreateWrite,
};

const HARDWARE: Hardware[] = [NI_HARDWARE, ETHERCAT_HARDWARE];

export const INTEGRATIONS: Integration[] = [...NETWORK, ...HARDWARE];

/** The hardware that the connect picker finds and configures. */
export const FIND_HARDWARE: Findable[] = [
  {
    ...NI.Device.HARDWARE,
    aliases: ["DAQ", "National Instruments"],
    useCreateRead: NI.Task.useCreateAnalogRead,
  },
  {
    ...LabJack.Device.HARDWARE,
    aliases: ["DAQ"],
    useCreateRead: LabJack.Task.useCreateRead,
  },
  ETHERCAT_HARDWARE,
];
