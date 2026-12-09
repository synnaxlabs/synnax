// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack } from "@synnaxlabs/client";

import { Arc } from "@/feature/arc";
import { Channel } from "@/feature/channel";
import { EtherCAT } from "@/feature/ethercat";
import { HTTP } from "@/feature/http";
import { Kafka } from "@/feature/kafka";
import { LabJack } from "@/feature/labjack";
import { Modbus } from "@/feature/modbus";
import { MQTT } from "@/feature/mqtt";
import { NI } from "@/feature/ni";
import { OPCUA } from "@/feature/opcua";
import { Rack } from "@/feature/rack";
import { Sift } from "@/feature/sift";
import { Task } from "@/feature/task";
import { FileBrowser } from "@/platform/file-browser";
import { Notifications } from "@/platform/notifications";
import { Panel } from "@/platform/panel";
import { Version } from "@/platform/version";

const NOTIFICATIONS: Notifications.Notification[] = [
  ...EtherCAT.Device.NOTIFICATIONS,
  ...EtherCAT.Slave.NOTIFICATIONS,
  ...NI.Device.NOTIFICATIONS,
  ...LabJack.Device.NOTIFICATIONS,
  ...Version.NOTIFICATIONS,
];

// The status of a hardware resource is the state that the Driver reports.
const HARDWARE_RULE: Notifications.Rule = {
  kind: () => "state",
  warningsDelayed: true,
};

/** The query that lists at most one device of an integration on the rack. */
const onRack = (key: rack.Key) => ({ where: { rack: { eq: key } }, limit: 1 });

const RULES: Notifications.Rules = {
  ethercat_master: HARDWARE_RULE,
  ethercat_slave: EtherCAT.Slave.NOTIFICATION_RULE,
  can_bus: HARDWARE_RULE,
  http_server: HARDWARE_RULE,
  kafka_cluster: HARDWARE_RULE,
  labjack_device: LabJack.Device.NOTIFICATION_RULE,
  modbus_server: HARDWARE_RULE,
  mqtt_broker: HARDWARE_RULE,
  ni_chassis: HARDWARE_RULE,
  opcua_server: HARDWARE_RULE,
  serial_port: HARDWARE_RULE,
  sift_environment: HARDWARE_RULE,
  udp_socket: HARDWARE_RULE,
  arc: Arc.NOTIFICATION_RULE,
  channel: Channel.NOTIFICATION_RULE,
  ni_device: NI.Device.NOTIFICATION_RULE,
  rack: Rack.NOTIFICATION_RULE,
  task: Task.createNotificationRule(
    [
      NI.Device.SCANNER,
      LabJack.Device.SCANNER,
      EtherCAT.Device.SCANNER,
      Task.createScanner(OPCUA.Device.SCAN_TYPE, (client, rack) =>
        client.opcua.servers.retrieve(onRack(rack)),
      ),
      Task.createScanner(Modbus.Device.SCAN_TYPE, (client, rack) =>
        client.modbus.servers.retrieve(onRack(rack)),
      ),
      Task.createScanner(HTTP.Device.SCAN_TYPE, (client, rack) =>
        client.http.servers.retrieve(onRack(rack)),
      ),
      Task.createScanner(Kafka.Cluster.SCAN_TYPE, (client, rack) =>
        client.kafka.clusters.retrieve(onRack(rack)),
      ),
      Task.createScanner(MQTT.Broker.SCAN_TYPE, (client, rack) =>
        client.mqtt.brokers.retrieve(onRack(rack)),
      ),
      Task.createScanner(Sift.Environment.SCAN_TYPE, (client, rack) =>
        client.sift.environments.retrieve(onRack(rack)),
      ),
    ],
    [
      FileBrowser.TASK_TYPE,
      HTTP.Device.SCAN_TYPE,
      Kafka.Cluster.SCAN_TYPE,
      MQTT.Broker.SCAN_TYPE,
    ],
  ),
};

const KEY_RULES: Notifications.KeyRules = Sift.NOTIFICATION_KEY_RULES;

export const Feed = () => <Notifications.Feed notifications={NOTIFICATIONS} />;

/** Notifies the status writes that the Core streams by the rules of each feature. */
export const useForward = (): void =>
  Notifications.useForward(RULES, KEY_RULES, Panel.useGetIsShown());
