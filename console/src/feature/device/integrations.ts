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
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import type { Device as PlatformDevice } from "@/platform/device";
import type { Task } from "@/platform/task";

/** The items an integration adds to the context menu of a rack whose Driver runs it. */
interface RackMenus {
  RackMenuItems?: ComponentType<PlatformDevice.RackMenuItemsProps>;
}

export interface Network extends PlatformDevice.Network, RackMenus {}

/** Hardware that the connect picker finds, configures, and creates tasks for. */
export interface Hardware extends PlatformDevice.Hardware, RackMenus {
  useCreateRead: Task.UseCreate;
  /** Creates a write task, for an integration whose devices can have outputs. */
  useCreateWrite?: Task.UseCreate;
}

export type Integration = Network | Hardware;

export const NETWORK: Network[] = [
  { ...OPCUA.Server.NETWORK, RackMenuItems: OPCUA.Device.RackMenuItems },
  Modbus.Server.NETWORK,
  HTTP.Server.NETWORK,
  Kafka.Cluster.NETWORK,
  MQTT.Broker.NETWORK,
  Sift.Environment.NETWORK,
  Serial.Port.NETWORK,
  TCP.Server.NETWORK,
  UDP.Socket.NETWORK,
  CAN.Bus.NETWORK,
];

/** The hardware that the connect picker finds and configures. */
export const HARDWARE: Hardware[] = [
  {
    ...NI.Device.HARDWARE,
    RackMenuItems: NI.RackMenuItems,
    useCreateRead: NI.Task.useCreateAnalogRead,
  },
  { ...LabJack.Device.HARDWARE, useCreateRead: LabJack.Task.useCreateRead },
  {
    ...EtherCAT.Device.HARDWARE,
    useCreateRead: EtherCAT.Task.useCreateRead,
    useCreateWrite: EtherCAT.Task.useCreateWrite,
  },
];

export const INTEGRATIONS: Integration[] = [...NETWORK, ...HARDWARE];
