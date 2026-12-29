// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { task } from "@synnaxlabs/client";

import { CAN } from "@/feature/can";
import { CoreLink } from "@/feature/core-link";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Logix } from "@/feature/logix";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { PagerDuty } from "@/feature/pagerduty";
import { RTSP } from "@/feature/rtsp";
import { Serial } from "@/feature/serial";
import { Sift } from "@/feature/sift";
import { Selector, SELECTOR_TAB_TYPE } from "@/feature/task/Selector";
import { TAB } from "@/feature/task/tab";
import {
  getIcon,
  getIntegration,
  getPlotChannels,
  parseType,
} from "@/feature/task/types";
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { WebSocket } from "@/feature/websocket";
import type { Command } from "@/platform/command";
import type { Panel } from "@/platform/panel";
import type { Task } from "@/platform/task";

export * from "@/feature/task/ContextMenu";
export * from "@/feature/task/link";
export * from "@/feature/task/notifications";
export * from "@/feature/task/search";
export * from "@/feature/task/Selector";
export * from "@/feature/task/tab";
export * from "@/feature/task/Toolbar";
export * from "@/feature/task/tree";
export * from "@/feature/task/types";
export * from "@/platform/task/external";

export const REGISTRY: Task.Registry = {
  getIcon,
  parseType,
  getPlotChannels,
  getIntegration,
};

export const COMMANDS: Command.Command[] = [
  ...CoreLink.Task.COMMANDS,
  ...EtherCAT.Task.COMMANDS,
  ...HTTP.Task.COMMANDS,
  ...Kafka.Task.COMMANDS,
  ...LabJack.Task.COMMANDS,
  ...Logix.Task.COMMANDS,
  ...Modbus.Task.COMMANDS,
  ...MQTT.Task.COMMANDS,
  ...NI.Task.COMMANDS,
  ...OPCUA.Task.COMMANDS,
  ...PagerDuty.Task.COMMANDS,
  ...RTSP.Task.COMMANDS,
  ...Sift.Task.COMMANDS,
  ...Serial.Task.COMMANDS,
  ...TCP.Task.COMMANDS,
  ...UDP.Task.COMMANDS,
  ...WebSocket.Task.COMMANDS,
  ...CAN.Task.COMMANDS,
];

export const TABS: Panel.Tabs = {
  [SELECTOR_TAB_TYPE]: Selector,
  [task.TYPE_RESOURCE_ID.type]: TAB,
};
