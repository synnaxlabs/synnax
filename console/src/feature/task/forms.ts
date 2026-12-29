// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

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

/** The form of each task type. A type that no user edits, such as a scan, has none. */
export const FORMS: Task.Forms = {
  ...CoreLink.Task.FORMS,
  ...EtherCAT.Task.FORMS,
  ...HTTP.Task.FORMS,
  ...Kafka.Task.FORMS,
  ...LabJack.Task.FORMS,
  ...Logix.Task.FORMS,
  ...Modbus.Task.FORMS,
  ...MQTT.Task.FORMS,
  ...NI.Task.FORMS,
  ...OPCUA.Task.FORMS,
  ...PagerDuty.Task.FORMS,
  ...RTSP.Task.FORMS,
  ...Sift.Task.FORMS,
  ...Serial.Task.FORMS,
  ...TCP.Task.FORMS,
  ...UDP.Task.FORMS,
  ...WebSocket.Task.FORMS,
  ...CAN.Task.FORMS,
};
