// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, serial } from "@synnaxlabs/client";

import { Settings } from "@/app/settings";
import { Arc } from "@/feature/arc";
import { Channel } from "@/feature/channel";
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
import { Rack } from "@/feature/rack";
import { RTSP } from "@/feature/rtsp";
import { Sift } from "@/feature/sift";
import { Task } from "@/feature/task";
import { FileBrowser } from "@/platform/file-browser";
import { Modals } from "@/platform/modals";
import { Notifications } from "@/platform/notifications";
import { Panel } from "@/platform/panel";
import { Version } from "@/platform/version";

const NOTIFICATIONS: Notifications.Notification[] = [
  ...EtherCAT.Slave.NOTIFICATIONS,
  ...NI.Device.NOTIFICATIONS,
  ...LabJack.Device.NOTIFICATIONS,
  ...Settings.NOTIFICATIONS,
  ...Version.NOTIFICATIONS,
];

// The status of a hardware resource is the state that the Driver reports.
const HARDWARE_RULE: Notifications.Rule = {
  kind: () => "state",
  warningsDelayed: true,
};

// The Core still writes statuses for legacy devices, which the Console no longer shows.
// A state of a thing never in use never notifies.
const LEGACY_DEVICE_RULE: Notifications.Rule = {
  kind: () => "state",
  inUse: async () => await Promise.resolve(false),
};

const RULES: Notifications.Rules = {
  core_link: CoreLink.NOTIFICATION_RULE,
  ethercat_master: HARDWARE_RULE,
  ethercat_slave: EtherCAT.Slave.NOTIFICATION_RULE,
  can_bus: HARDWARE_RULE,
  http_server: HARDWARE_RULE,
  kafka_cluster: HARDWARE_RULE,
  labjack_device: LabJack.Device.NOTIFICATION_RULE,
  logix_controller: HARDWARE_RULE,
  modbus_server: HARDWARE_RULE,
  mqtt_broker: HARDWARE_RULE,
  ni_chassis: HARDWARE_RULE,
  opcua_server: HARDWARE_RULE,
  rtsp_camera: HARDWARE_RULE,
  serial_port: HARDWARE_RULE,
  sift_environment: HARDWARE_RULE,
  tcp_server: HARDWARE_RULE,
  udp_socket: HARDWARE_RULE,
  websocket_server: HARDWARE_RULE,
  arc: Arc.NOTIFICATION_RULE,
  calculation: Channel.CALCULATION_NOTIFICATION_RULE,
  device: LEGACY_DEVICE_RULE,
  ni_device: NI.Device.NOTIFICATION_RULE,
  rack: Rack.NOTIFICATION_RULE,
  task: CoreLink.withLinkInPlace(
    Task.createNotificationRule(
      [
        EtherCAT.Device.SCANNER,
        HTTP.Device.SCANNER,
        Kafka.Cluster.SCANNER,
        LabJack.Device.SCANNER,
        Logix.Controller.SCANNER,
        Modbus.Device.SCANNER,
        MQTT.Broker.SCANNER,
        NI.Device.SCANNER,
        OPCUA.Device.SCANNER,
        RTSP.Camera.SCANNER,
        Sift.Environment.SCANNER,
      ],
      [
        can.SCAN_TYPE,
        FileBrowser.TASK_TYPE,
        HTTP.Device.SCAN_TYPE,
        Kafka.Cluster.SCAN_TYPE,
        MQTT.Broker.SCAN_TYPE,
        serial.SCAN_TYPE,
      ],
    ),
  ),
};

const KEY_RULES: Notifications.KeyRules = {
  ...CoreLink.NOTIFICATION_KEY_RULES,
  ...Sift.NOTIFICATION_KEY_RULES,
};

export const Feed = () => <Notifications.Feed notifications={NOTIFICATIONS} />;

/** Notifies the status writes that the Core streams by the rules of each feature. */
export const useForward = (): void => {
  const modals = Modals.useStore("Notifications.useForward");
  const isTabShown = Panel.useGetIsShown();
  const isShown: Notifications.IsShown = async (id) =>
    modals.isShowing(id) || (await isTabShown(id));
  Notifications.useForward(RULES, KEY_RULES, isShown);
};
