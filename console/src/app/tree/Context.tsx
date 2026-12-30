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
import { CAN } from "@/feature/can";
import { Channel } from "@/feature/channel";
import { EtherCAT } from "@/feature/ethercat";
import { Group } from "@/feature/group";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { LinePlot } from "@/feature/lineplot";
import { Log } from "@/feature/log";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { Project } from "@/feature/project";
import { Rack } from "@/feature/rack";
import { RTSP } from "@/feature/rtsp";
import { Schematic } from "@/feature/schematic";
import { Secret } from "@/feature/secret";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { Table } from "@/feature/table";
import { Task } from "@/feature/task";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { Video } from "@/feature/video";
import { WebSocket } from "@/feature/websocket";
import { Group as PlatformGroup } from "@/platform/group";
import { Tree } from "@/platform/tree";

// The records that groups list, in order, wired here rather than by each feature.
const GROUP_MEMBERS: Group.Member[] = [
  Channel.GROUP_MEMBER,
  Rack.GROUP_MEMBER,
  NI.Chassis.GROUP_MEMBER,
  NI.GROUP_MEMBER,
  EtherCAT.Master.GROUP_MEMBER,
  OPCUA.GROUP_MEMBER,
  MQTT.GROUP_MEMBER,
  Kafka.GROUP_MEMBER,
  Sift.GROUP_MEMBER,
  HTTP.GROUP_MEMBER,
  LabJack.GROUP_MEMBER,
  Logix.GROUP_MEMBER,
  Modbus.GROUP_MEMBER,
  TCP.GROUP_MEMBER,
  Serial.GROUP_MEMBER,
  UDP.GROUP_MEMBER,
  WebSocket.GROUP_MEMBER,
  RTSP.GROUP_MEMBER,
  Schematic.GROUP_MEMBER,
  LinePlot.GROUP_MEMBER,
  Log.GROUP_MEMBER,
  Table.GROUP_MEMBER,
  Video.GROUP_MEMBER,
];

const GROUP_ITEMS = Group.createTreeItems(GROUP_MEMBERS);

const TREE_ITEMS: Tree.Items = {
  ...Arc.TREE_ITEMS,
  ...Channel.TREE_ITEMS,
  ...NI.Chassis.TREE_ITEMS,
  ...NI.TREE_ITEMS,
  ...OPCUA.TREE_ITEMS,
  ...MQTT.TREE_ITEMS,
  ...Kafka.TREE_ITEMS,
  ...Sift.TREE_ITEMS,
  ...HTTP.TREE_ITEMS,
  ...EtherCAT.Master.TREE_ITEMS,
  ...EtherCAT.Slave.TREE_ITEMS,
  ...LabJack.TREE_ITEMS,
  ...Logix.TREE_ITEMS,
  ...Modbus.TREE_ITEMS,
  ...TCP.TREE_ITEMS,
  ...Serial.TREE_ITEMS,
  ...UDP.TREE_ITEMS,
  ...WebSocket.TREE_ITEMS,
  ...RTSP.TREE_ITEMS,
  ...CAN.TREE_ITEMS,
  ...GROUP_ITEMS,
  ...LinePlot.TREE_ITEMS,
  ...Log.TREE_ITEMS,
  ...Project.TREE_ITEMS,
  ...Rack.TREE_ITEMS,
  ...Schematic.TREE_ITEMS,
  ...Secret.TREE_ITEMS,
  ...Table.TREE_ITEMS,
  ...Video.TREE_ITEMS,
  ...Task.TREE_ITEMS,
};

const ROOT_ITEMS: Tree.Items = {
  arc_directory: Arc.TREE_ITEMS.arc_directory,
  channel: GROUP_ITEMS.group,
  device: GROUP_ITEMS.group,
};

export interface ContextProps extends PropsWithChildren<{}> {}

export const Context = ({ children }: ContextProps): ReactElement => (
  <Tree.Provider
    items={TREE_ITEMS}
    rootItems={ROOT_ITEMS}
    contextMenus={PlatformGroup.TREE_CONTEXT_MENUS}
  >
    {children}
  </Tree.Provider>
);
