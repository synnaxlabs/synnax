// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type rack, resource, type Synnax } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";

import { Tree } from "@/platform/tree";

export interface DeviceWhere {
  rack: { eq: rack.Key } | { in: rack.Key[] };
  /** False leaves out the devices that sit in a folder. */
  grouped?: false;
}

/**
 * Returns the live lists that together hold the devices of the racks. A module shows
 * through its chassis or master, which a delete takes along with it.
 */
export const listDevices = (client: Synnax, where: DeviceWhere): Tree.Source[] => [
  Tree.createSource(client.ni.chassis, { where }, Tree.toResource("ni_chassis")),
  Tree.createSource(
    client.ni.devices,
    { where: { ...where, nested: false } },
    Tree.toResource("ni_device"),
  ),
  Tree.createSource(client.opcua.servers, { where }, Tree.toResource("opcua_server")),
  Tree.createSource(client.mqtt.brokers, { where }, Tree.toResource("mqtt_broker")),
  Tree.createSource(client.kafka.clusters, { where }, Tree.toResource("kafka_cluster")),
  Tree.createSource(
    client.sift.environments,
    { where },
    Tree.toResource("sift_environment"),
  ),
  Tree.createSource(client.http.servers, { where }, Tree.toResource("http_server")),
  Tree.createSource(
    client.ethercat.masters,
    { where },
    Tree.toResource("ethercat_master"),
  ),
  Tree.createSource(
    client.labjack.devices,
    { where },
    Tree.toResource("labjack_device"),
  ),
  Tree.createSource(
    client.logix.controllers,
    { where },
    Tree.toResource("logix_controller"),
  ),
  Tree.createSource(client.modbus.servers, { where }, Tree.toResource("modbus_server")),
  Tree.createSource(client.tcp.servers, { where }, Tree.toResource("tcp_server")),
  Tree.createSource(client.serial.ports, { where }, Tree.toResource("serial_port")),
  Tree.createSource(client.udp.sockets, { where }, Tree.toResource("udp_socket")),
  Tree.createSource(
    client.websocket.servers,
    { where },
    Tree.toResource("websocket_server"),
  ),
  Tree.createSource(client.rtsp.cameras, { where }, Tree.toResource("rtsp_camera")),
  Tree.createSource(
    client.can.buses,
    { where: { rack: where.rack } },
    Tree.toResource("can_bus"),
  ),
];

type RetrieveDevicesQuery = { racks: rack.Key[] };

const toIDs = (windows: Tree.Window[]): resource.ID[] =>
  windows.flatMap(({ resources }) => resources.map(({ id }) => id));

const getCachedIDs = (sources: Tree.Source[]): resource.ID[] | undefined => {
  const windows = sources.map((source) => source.getCached());
  return windows.every((window) => window != null) ? toIDs(windows) : undefined;
};

/** The IDs of the devices on the racks. */
export const { useResult: useDevices } = Flux.createRetrieve<
  RetrieveDevicesQuery,
  resource.ID[]
>({
  name: "devices",
  equal: (prev, next) =>
    prev.length === next.length &&
    prev.every((id, i) => resource.idsEqual(id, next[i])),
  retrieve: async ({ client, query: { racks } }) =>
    toIDs(
      await Promise.all(
        listDevices(client, { rack: { in: racks } }).map(
          async (source) => await source.retrieve(),
        ),
      ),
    ),
  onChange: ({ client, query: { racks } }, handler) => {
    const sources = listDevices(client, { rack: { in: racks } });
    const releases = sources.map((source) =>
      source.onChange(() => handler(getCachedIDs(sources))),
    );
    return () => releases.forEach((release) => release());
  },
  getCached: ({ client, query: { racks } }) =>
    getCachedIDs(listDevices(client, { rack: { in: racks } })),
});
