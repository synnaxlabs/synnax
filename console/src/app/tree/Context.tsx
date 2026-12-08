// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { PropsWithChildren, ReactElement } from "react";

import { Arc } from "@/feature/arc";
import { Channel } from "@/feature/channel";
import { Device } from "@/feature/device";
import { EtherCAT } from "@/feature/ethercat";
import { Group } from "@/feature/group";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { LinePlot } from "@/feature/lineplot";
import { Log } from "@/feature/log";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { Panel } from "@/feature/panel";
import { Project } from "@/feature/project";
import { Rack } from "@/feature/rack";
import { Schematic } from "@/feature/schematic";
import { Secret } from "@/feature/secret";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { FLAGS } from "@/flags";
import { Group as PlatformGroup } from "@/platform/group";
import { Tree } from "@/platform/tree";

// The records that groups list, in order, wired here rather than by each feature.
const GROUP_MEMBERS: Group.Member[] = [
  Channel.GROUP_MEMBER,
  Rack.GROUP_MEMBER,
  Device.GROUP_MEMBER,
  NI.Chassis.GROUP_MEMBER,
  NI.GROUP_MEMBER,
  EtherCAT.Master.GROUP_MEMBER,
  ...(FLAGS.typedOPCUAServers ? [OPCUA.Server.GROUP_MEMBER] : []),
  ...(FLAGS.typedMQTTBrokers ? [MQTT.Broker.GROUP_MEMBER] : []),
  ...(FLAGS.typedKafkaClusters ? [Kafka.Cluster.GROUP_MEMBER] : []),
  ...(FLAGS.typedSiftEnvironments ? [Sift.Environment.GROUP_MEMBER] : []),
  ...(FLAGS.typedHTTPServers ? [HTTP.Server.GROUP_MEMBER] : []),
  ...(FLAGS.typedLabJackDevices ? [LabJack.Device.GROUP_MEMBER] : []),
  ...(FLAGS.typedModbusServers ? [Modbus.Server.GROUP_MEMBER] : []),
  ...(FLAGS.typedTCPServers ? [TCP.Server.GROUP_MEMBER] : []),
  ...(FLAGS.typedSerialPorts ? [Serial.Port.GROUP_MEMBER] : []),
  ...(FLAGS.typedUDPSockets ? [UDP.Socket.GROUP_MEMBER] : []),
  Project.GROUP_MEMBER,
  Schematic.GROUP_MEMBER,
  LinePlot.GROUP_MEMBER,
  Log.GROUP_MEMBER,
  Table.GROUP_MEMBER,
  Panel.GROUP_MEMBER,
];

const TREE_ITEMS: Tree.Items = {
  ...Arc.TREE_ITEMS,
  ...Channel.TREE_ITEMS,
  ...Device.TREE_ITEMS,
  ...NI.Chassis.TREE_ITEMS,
  ...NI.TREE_ITEMS,
  ...(FLAGS.typedOPCUAServers ? OPCUA.Server.TREE_ITEMS : {}),
  ...(FLAGS.typedMQTTBrokers ? MQTT.Broker.TREE_ITEMS : {}),
  ...(FLAGS.typedKafkaClusters ? Kafka.Cluster.TREE_ITEMS : {}),
  ...(FLAGS.typedSiftEnvironments ? Sift.Environment.TREE_ITEMS : {}),
  ...(FLAGS.typedHTTPServers ? HTTP.Server.TREE_ITEMS : {}),
  ...EtherCAT.Master.TREE_ITEMS,
  ...EtherCAT.Slave.TREE_ITEMS,
  ...(FLAGS.typedLabJackDevices ? LabJack.Device.TREE_ITEMS : {}),
  ...(FLAGS.typedModbusServers ? Modbus.Server.TREE_ITEMS : {}),
  ...(FLAGS.typedTCPServers ? TCP.Server.TREE_ITEMS : {}),
  ...(FLAGS.typedSerialPorts ? Serial.Port.TREE_ITEMS : {}),
  ...(FLAGS.typedUDPSockets ? UDP.Socket.TREE_ITEMS : {}),
  ...Group.createTreeItems(GROUP_MEMBERS),
  ...LinePlot.TREE_ITEMS,
  ...Log.TREE_ITEMS,
  ...Panel.TREE_ITEMS,
  ...Project.TREE_ITEMS,
  ...Rack.TREE_ITEMS,
  ...Schematic.TREE_ITEMS,
  ...Secret.TREE_ITEMS,
  ...Table.TREE_ITEMS,
  ...Task.TREE_ITEMS,
};

export interface ContextProps extends PropsWithChildren<{}> {}

export const Context = ({ children }: ContextProps): ReactElement => (
  <Tree.Provider items={TREE_ITEMS} contextMenus={PlatformGroup.TREE_CONTEXT_MENUS}>
    {children}
  </Tree.Provider>
);
