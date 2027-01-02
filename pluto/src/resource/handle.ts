// Copyright 2027 Synnax Labs, Inc.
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

/** The texts that stand for a record with a handle. The name can be empty. */
export interface Handled {
  name: string;
  handle: string;
}

/** The calls that every client of a record with a handle answers. */
interface HandledClient {
  retrieve(key: string): Promise<Handled>;
  dispatch(
    key: string,
    action: SetHandle,
    opts?: { unrecorded: true },
  ): Promise<unknown>;
}

/** The client of each type. A null type has no handle, or no menu that changes it. */
const CLIENTS: Record<resource.Type, ((client: Synnax) => HandledClient) | null> = {
  arc: (client) => client.arcs,
  arc_folder: (client) => client.arcs.folders,
  builtin: null,
  calculation: null,
  can_bus: (client) => client.can.buses,
  certificate: (client) => client.certificates,
  channel: ({ channels }) => ({
    retrieve: async (key) => await channels.retrieve(Number(key)),
    dispatch: async (key, action) => await channels.dispatch(Number(key), action),
  }),
  color: null,
  commit: null,
  device: null,
  enumeration: null,
  ethercat_master: (client) => client.ethercat.masters,
  ethercat_slave: (client) => client.ethercat.slaves,
  framer: null,
  git_remote: null,
  group: (client) => client.groups,
  http_server: (client) => client.http.servers,
  icd: (client) => client.icds,
  kafka_cluster: (client) => client.kafka.clusters,
  label: null,
  labjack_device: (client) => client.labjack.devices,
  lineplot: (client) => client.linePlots,
  log: (client) => client.logs,
  logix_controller: (client) => client.logix.controllers,
  modbus_server: (client) => client.modbus.servers,
  mqtt_broker: (client) => client.mqtt.brokers,
  ni_chassis: (client) => client.ni.chassis,
  ni_device: (client) => client.ni.devices,
  node: null,
  opcua_server: (client) => client.opcua.servers,
  panel: (client) => client.panels,
  policy: null,
  project: (client) => client.projects,
  rack: null,
  range: null,
  retention_rule: null,
  role: null,
  rtsp_camera: (client) => client.rtsp.cameras,
  scale: null,
  schematic: (client) => client.schematics,
  schematic_symbol: null,
  secret: (client) => client.secrets,
  serial_port: (client) => client.serial.ports,
  sift_environment: (client) => client.sift.environments,
  status: null,
  table: (client) => client.tables,
  task: (client) => client.tasks,
  tcp_server: (client) => client.tcp.servers,
  text_style: null,
  udp_socket: (client) => client.udp.sockets,
  user: null,
  video: (client) => client.videos,
  view: null,
  websocket_server: (client) => client.websocket.servers,
};

const clientOf = (client: Synnax, { type }: resource.ID): HandledClient => {
  const get = CLIENTS[type];
  if (get == null)
    throw new UnexpectedError(`no client changes the handle of a ${type}`);
  return get(client);
};

/**
 * Retrieves the name of a record, and the handle that files, scripts, and Arc use.
 * @throws {NotFoundError} if the record does not exist.
 */
export const retrieveHandled = async (
  client: Synnax,
  id: resource.ID,
): Promise<Handled> => {
  const { name, handle } = await clientOf(client, id).retrieve(id.key);
  return { name, handle };
};

/** Returns why the Core refused a handle, as an error whose message is a sentence. */
export const handleRefusal = (error: unknown): Error => {
  const cause = PathError.matchExact(error) ? error.error : error;
  const { description = "" } = status.fromException(cause, "");
  return new Error(strings.startSentence(description), { cause: error });
};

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
    throw handleRefusal(e);
  }
};
