// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  PathError,
  type resource,
  status,
  type Synnax,
  UnexpectedError,
} from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

interface SetHandle {
  type: "set";
  set: { path: string[]; value: string; guards: [] };
}

/** The calls that every client of a record with a handle answers. */
interface HandledClient {
  retrieve(key: string): Promise<{ handle: string }>;
  dispatch(
    key: string,
    action: SetHandle,
    opts?: { unrecorded: true },
  ): Promise<unknown>;
}

const CLIENTS = {
  arc: (client) => client.arcs,
  arc_directory: (client) => client.arcs.directories,
  can_bus: (client) => client.can.buses,
  certificate: (client) => client.certificates,
  ethercat_master: (client) => client.ethercat.masters,
  ethercat_slave: (client) => client.ethercat.slaves,
  group: (client) => client.groups,
  http_server: (client) => client.http.servers,
  icd: (client) => client.icds,
  kafka_cluster: (client) => client.kafka.clusters,
  labjack_device: (client) => client.labjack.devices,
  lineplot: (client) => client.linePlots,
  log: (client) => client.logs,
  logix_controller: (client) => client.logix.controllers,
  modbus_server: (client) => client.modbus.servers,
  mqtt_broker: (client) => client.mqtt.brokers,
  ni_chassis: (client) => client.ni.chassis,
  ni_device: (client) => client.ni.devices,
  opcua_server: (client) => client.opcua.servers,
  panel: (client) => client.panels,
  project: (client) => client.projects,
  rtsp_camera: (client) => client.rtsp.cameras,
  schematic: (client) => client.schematics,
  secret: (client) => client.secrets,
  serial_port: (client) => client.serial.ports,
  sift_environment: (client) => client.sift.environments,
  table: (client) => client.tables,
  task: (client) => client.tasks,
  tcp_server: (client) => client.tcp.servers,
  udp_socket: (client) => client.udp.sockets,
  video: (client) => client.videos,
  websocket_server: (client) => client.websocket.servers,
} satisfies Partial<Record<resource.Type, (client: Synnax) => HandledClient>>;

const clientOf = (client: Synnax, { type }: resource.ID): HandledClient => {
  if (!(type in CLIENTS))
    throw new UnexpectedError(`no client changes the handle of a ${type}`);
  return CLIENTS[type as keyof typeof CLIENTS](client);
};

/**
 * Retrieves the handle that files and Arc programs name a record by.
 * @throws {NotFoundError} if the record does not exist.
 */
export const retrieveHandle = async (
  client: Synnax,
  id: resource.ID,
): Promise<string> => (await clientOf(client, id).retrieve(id.key)).handle;

/**
 * Changes the handle of a record. The change is no undo entry of its document.
 * @throws {Error} if the Core refuses the handle. The message is the Core's reason, as
 * a sentence.
 */
export const changeHandle = async (
  client: Synnax,
  id: resource.ID,
  handle: string,
): Promise<void> => {
  const records = clientOf(client, id);
  try {
    await records.dispatch(
      id.key,
      { type: "set", set: { path: ["handle"], value: handle, guards: [] } },
      { unrecorded: true },
    );
  } catch (e) {
    const cause = PathError.matchExact(e) ? e.error : e;
    const { description, message } = status.fromException(cause, "");
    throw new Error(strings.startSentence(description || message), { cause: e });
  }
};
