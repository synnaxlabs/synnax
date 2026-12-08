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
import { FLAGS } from "@/flags";
import type { Device as PlatformDevice } from "@/platform/device";
import type { Task } from "@/platform/task";

/**
 * The menu items of an integration. Its device items call its tasks, whose forms use
 * its descriptor, so the descriptor cannot hold them.
 */
interface Menus {
  /** The items it adds to the context menu of one of its devices. */
  ContextMenuItems: ComponentType<PlatformDevice.ContextMenuItemsProps>;
  /** The items it adds to the context menu of a rack whose Driver runs it. */
  RackMenuItems?: ComponentType<PlatformDevice.RackMenuItemsProps>;
}

export interface Network extends PlatformDevice.Network, Menus {}

export interface Hardware extends PlatformDevice.Hardware, Menus {
  useCreateRead: Task.UseCreate;
  /** Creates a write task, for an integration whose devices can have outputs. */
  useCreateWrite?: Task.UseCreate;
}

export type Integration = Network | Hardware;

export const NETWORK: Network[] = [
  {
    ...(FLAGS.typedOPCUAServers ? OPCUA.Server.NETWORK : OPCUA.Device.NETWORK),
    ContextMenuItems: OPCUA.ContextMenuItems,
    RackMenuItems: OPCUA.Device.RackMenuItems,
  },
  { ...Modbus.Device.NETWORK, ContextMenuItems: Modbus.ContextMenuItems },
  { ...HTTP.Device.NETWORK, ContextMenuItems: HTTP.ContextMenuItems },
  { ...Kafka.Device.NETWORK, ContextMenuItems: Kafka.ContextMenuItems },
  { ...MQTT.Device.NETWORK, ContextMenuItems: MQTT.ContextMenuItems },
  { ...Sift.Device.NETWORK, ContextMenuItems: Sift.ContextMenuItems },
  { ...Serial.Device.NETWORK, ContextMenuItems: Serial.ContextMenuItems },
  { ...TCP.Device.NETWORK, ContextMenuItems: TCP.ContextMenuItems },
  { ...UDP.Device.NETWORK, ContextMenuItems: UDP.ContextMenuItems },
  { ...CAN.Device.NETWORK, ContextMenuItems: CAN.ContextMenuItems },
];

const withNIMenus = (hardware: PlatformDevice.Hardware): Hardware => ({
  ...hardware,
  ContextMenuItems: NI.ContextMenuItems,
  RackMenuItems: NI.RackMenuItems,
  useCreateRead: NI.Task.useCreateAnalogRead,
});

const NI_HARDWARE = withNIMenus(NI.Device.HARDWARE);

const withLabJackMenus = (hardware: PlatformDevice.Hardware): Hardware => ({
  ...hardware,
  ContextMenuItems: LabJack.ContextMenuItems,
  useCreateRead: LabJack.Task.useCreateRead,
});

const LABJACK_HARDWARE = withLabJackMenus(LabJack.Device.HARDWARE);

export const HARDWARE: Hardware[] = [
  NI_HARDWARE,
  LABJACK_HARDWARE,
  {
    ...EtherCAT.Device.HARDWARE,
    ContextMenuItems: EtherCAT.ContextMenuItems,
    useCreateRead: EtherCAT.Task.useCreateRead,
    useCreateWrite: EtherCAT.Task.useCreateWrite,
  },
];

export const INTEGRATIONS: Integration[] = [...NETWORK, ...HARDWARE];

const typed = (h: Hardware): Hardware => {
  if (h === NI_HARDWARE) return withNIMenus(NI.Device.TYPED_HARDWARE);
  if (FLAGS.typedLabJackDevices && h === LABJACK_HARDWARE)
    return withLabJackMenus(LabJack.Device.TYPED_HARDWARE);
  return h;
};

/**
 * The hardware that the connect picker finds and configures. NI lists and configures
 * the typed device table, and LabJack does too with `typedLabJackDevices` on.
 */
export const FIND_HARDWARE: Hardware[] = HARDWARE.map(typed);

const TYPED_CONNECTS: Record<string, Network["Connect"]> = {
  ...(FLAGS.typedModbusServers
    ? { [Modbus.Device.INTEGRATION_KEY]: Modbus.Server.Connect }
    : {}),
  ...(FLAGS.typedTCPServers
    ? { [TCP.Device.INTEGRATION_KEY]: TCP.Server.Connect }
    : {}),
  ...(FLAGS.typedSerialPorts
    ? { [Serial.Device.INTEGRATION_KEY]: Serial.Port.Connect }
    : {}),
  ...(FLAGS.typedUDPSockets
    ? { [UDP.Device.INTEGRATION_KEY]: UDP.Socket.Connect }
    : {}),
};

/**
 * The integrations that the connect picker connects by address. With
 * `typedModbusServers` or `typedTCPServers` on, a new Modbus or TCP server goes to its
 * typed server table. With `typedSerialPorts` or `typedUDPSockets` on, a new serial
 * port or UDP socket goes to its typed table.
 */
export const CONNECT_NETWORK: Network[] = NETWORK.map((n) => {
  const Connect = TYPED_CONNECTS[n.key];
  return Connect == null ? n : { ...n, Connect };
});
