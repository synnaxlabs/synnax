// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, ethercat, task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { strings } from "@synnaxlabs/x";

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
import { TCP } from "@/feature/tcp";
import { UDP } from "@/feature/udp";
import { WebSocket } from "@/feature/websocket";
import type { Task } from "@/platform/task";

export const INTEGRATIONS: Task.Integration[] = [
  Logix.Task.INTEGRATION,
  EtherCAT.Task.INTEGRATION,
  HTTP.Task.INTEGRATION,
  Kafka.Task.INTEGRATION,
  LabJack.Task.INTEGRATION,
  Modbus.Task.INTEGRATION,
  MQTT.Task.INTEGRATION,
  NI.Task.INTEGRATION,
  OPCUA.Task.INTEGRATION,
  PagerDuty.Task.INTEGRATION,
  RTSP.Task.INTEGRATION,
  Sift.Task.INTEGRATION,
  Serial.Task.INTEGRATION,
  TCP.Task.INTEGRATION,
  UDP.Task.INTEGRATION,
  WebSocket.Task.INTEGRATION,
  CAN.Task.INTEGRATION,
  CoreLink.Task.INTEGRATION,
];

const PLOT_CHANNELS: Record<string, Task.PlotChannels> = Object.fromEntries(
  INTEGRATIONS.flatMap(({ plotChannels }) => Object.entries(plotChannels ?? {})),
);

export const getPlotChannels = (type: string): Task.PlotChannels | undefined =>
  PLOT_CHANNELS[type];

const TASK_ICON = <Icon.Task />;

export const getIcon = (type: string): Icon.ReactElement =>
  INTEGRATIONS.find(({ prefix }) => type.startsWith(prefix))?.icon ?? TASK_ICON;

export const getIntegration = (type: string): Task.Integration | undefined =>
  INTEGRATIONS.find(({ prefix }) => prefix === type.split("_")[0]);

export const parseType = (type: string): string => {
  const [first, ...rest] = type.split("_");
  const name = getIntegration(type)?.name ?? strings.capitalize(first);
  return `${[name, ...rest].join(" ")} task`;
};

// The task types whose Start creates the channels that their configs name.
const OWNED_CHANNELS: Record<string, (config: unknown) => channel.Key[]> = {
  [EtherCAT.Task.READ_TYPE]: EtherCAT.Task.readChannelsOf,
  [EtherCAT.Task.WRITE_TYPE]: EtherCAT.Task.writeChannelsOf,
};

/**
 * @returns the keys of the channels that the Start of the task creates. A task of a
 * type that names channels it does not own, such as a Sift upload, returns none.
 */
export const ownedChannelsOf = ({
  type,
  config,
}: Pick<task.Payload, "type" | "config">): channel.Key[] =>
  OWNED_CHANNELS[type]?.(config) ?? [];

// The task types whose restore checks that the EtherCAT slaves of their configs exist.
const SLAVES: Record<string, (config: unknown) => ethercat.slave.Key[]> = {
  [EtherCAT.Task.READ_TYPE]: EtherCAT.Task.slavesOf,
  [EtherCAT.Task.WRITE_TYPE]: EtherCAT.Task.slavesOf,
};

/** @returns the keys of the EtherCAT slaves that the config of the task names. */
export const slavesOf = ({
  type,
  config,
}: Pick<task.Payload, "type" | "config">): ethercat.slave.Key[] =>
  SLAVES[type]?.(config) ?? [];
