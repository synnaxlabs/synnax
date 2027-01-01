// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat, ni, type rack, resource, type Synnax } from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, destructor } from "@synnaxlabs/x";

import { Tree } from "@/platform/tree";

export interface DeviceWhere {
  rack: { eq: rack.Key } | { in: rack.Key[] };
  /** False leaves out the devices that sit in a folder. */
  grouped?: false;
}

/**
 * Returns the live lists that together hold the devices on the racks. No list holds a
 * module, which sits in its chassis or master.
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

const watchDevices = ({
  client,
  query: { racks },
}: Flux.RetrieveParams<RetrieveDevicesQuery>) => {
  const where: DeviceWhere = { rack: { in: racks } };
  return {
    devices: listDevices(client, where),
    modules: client.ni.devices.watch({ where: { ...where, nested: true } }),
    slaves: client.ethercat.slaves.watch({ where }),
  };
};

// A chassis or master can move to another rack and leave modules behind, which no
// delete of a listed device removes.
const toIDs = (
  devices: Tree.Window[],
  modules: ni.device.Device[],
  slaves: ethercat.slave.Slave[],
): resource.ID[] => {
  const ids = devices.flatMap(({ resources }) => resources.map(({ id }) => id));
  const listed = new Set(ids.map((id) => resource.idToString(id)));
  const isListed = (id: resource.ID) => listed.has(resource.idToString(id));
  return [
    ...ids,
    ...modules
      .filter(
        ({ chassis }) => chassis == null || !isListed(ni.chassis.resourceID(chassis)),
      )
      .map(({ key }) => ni.device.resourceID(key)),
    ...slaves
      .filter(({ master }) => !isListed(ethercat.master.resourceID(master)))
      .map(({ key }) => ethercat.slave.resourceID(key)),
  ];
};

const getCachedIDs = ({
  devices,
  modules,
  slaves,
}: ReturnType<typeof watchDevices>): resource.ID[] | undefined => {
  const windows = devices.map((list) => list.getCached());
  const moduleWindow = modules.getCached();
  const slaveWindow = slaves.getCached();
  if (moduleWindow == null || slaveWindow == null) return undefined;
  if (!windows.every((window) => window != null)) return undefined;
  return toIDs(windows, moduleWindow.records, slaveWindow.records);
};

/**
 * The IDs of the devices on the racks. A module counts only when its chassis or master
 * is not on them.
 */
export const { useResult: useDevices } = Flux.createRetrieve<
  RetrieveDevicesQuery,
  resource.ID[]
>({
  name: "devices",
  equal: deep.equal,
  retrieve: async (params) => {
    const { devices, modules, slaves } = watchDevices(params);
    const [moduleWindow, slaveWindow, ...windows] = await Promise.all([
      modules.retrieve(),
      slaves.retrieve(),
      ...devices.map(async (list) => await list.retrieve()),
    ]);
    return toIDs(windows, moduleWindow.records, slaveWindow.records);
  },
  onChange: (params, handler) => {
    const lists = watchDevices(params);
    const notify = () => handler(getCachedIDs(lists));
    const releases = [...lists.devices, lists.modules, lists.slaves].map((list) =>
      list.onChange(notify),
    );
    return () => destructor.unwind(...releases);
  },
  getCached: (params) => getCachedIDs(watchDevices(params)),
});
