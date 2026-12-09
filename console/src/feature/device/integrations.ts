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

/** Hardware that the connect picker finds, configures, and creates tasks for. */
export interface Findable extends PlatformDevice.Hardware {
  useCreateRead: Task.UseCreate;
  /** Creates a write task, for an integration whose devices can have outputs. */
  useCreateWrite?: Task.UseCreate;
}

export interface Hardware extends Findable, Menus {}

export type Integration = Network | Hardware;

export const NETWORK: Network[] = [
  {
    ...OPCUA.Server.NETWORK,
    ContextMenuItems: OPCUA.ContextMenuItems,
    RackMenuItems: OPCUA.Device.RackMenuItems,
  },
  { ...Modbus.Server.NETWORK, ContextMenuItems: Modbus.ContextMenuItems },
  { ...HTTP.Server.NETWORK, ContextMenuItems: HTTP.ContextMenuItems },
  { ...Kafka.Cluster.NETWORK, ContextMenuItems: Kafka.ContextMenuItems },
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

const ETHERCAT_HARDWARE: Hardware = {
  ...EtherCAT.Device.HARDWARE,
  ContextMenuItems: EtherCAT.ContextMenuItems,
  useCreateRead: EtherCAT.Task.useCreateRead,
  useCreateWrite: EtherCAT.Task.useCreateWrite,
};

export const HARDWARE: Hardware[] = [NI_HARDWARE, ETHERCAT_HARDWARE];

export const INTEGRATIONS: Integration[] = [...NETWORK, ...HARDWARE];

/**
 * The hardware that the connect picker finds and configures, from the typed device
 * tables of NI and LabJack.
 */
export const FIND_HARDWARE: Findable[] = [
  withNIMenus(NI.Device.TYPED_HARDWARE),
  { ...LabJack.Device.HARDWARE, useCreateRead: LabJack.Task.useCreateRead },
  ETHERCAT_HARDWARE,
];

const TYPED_CONNECTS: Record<string, Network["Connect"]> = {
  ...(FLAGS.typedTCPServers
    ? { [TCP.Device.INTEGRATION_KEY]: TCP.Server.Connect }
    : {}),
  ...(FLAGS.typedSerialPorts
    ? { [Serial.Device.INTEGRATION_KEY]: Serial.Port.Connect }
    : {}),
  ...(FLAGS.typedUDPSockets
    ? { [UDP.Device.INTEGRATION_KEY]: UDP.Socket.Connect }
    : {}),
  ...(FLAGS.typedCANBuses ? { [CAN.Device.INTEGRATION_KEY]: CAN.Bus.Connect } : {}),
};

/**
 * The integrations that the connect picker connects by address. With `typedTCPServers`
 * on, a new TCP server goes to its typed server table. With `typedSerialPorts`,
 * `typedUDPSockets`, or `typedCANBuses` on, a new serial port, UDP socket, or CAN bus
 * goes to its typed table.
 */
export const CONNECT_NETWORK: Network[] = NETWORK.map((n) => {
  const Connect = TYPED_CONNECTS[n.key];
  return Connect == null ? n : { ...n, Connect };
});
