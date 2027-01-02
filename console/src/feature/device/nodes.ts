// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  ethercat,
  group,
  ni,
  query,
  rack,
  type resource,
  type Synnax,
} from "@synnaxlabs/client";
import { Flux } from "@synnaxlabs/pluto";
import { deep, destructor } from "@synnaxlabs/x";

import { Tree } from "@/platform/tree";

/** The fields of a device that place it in the tree. */
interface Device {
  key: string;
  name: string;
  rack: rack.Key;
  group?: group.Key;
  /** The chassis of an NI module. */
  chassis?: ni.chassis.Key;
  /** The master of an EtherCAT slave. */
  master?: ethercat.master.Key;
}

interface Table {
  watch: {
    (keys: string[]): query.Live<Device[]>;
    (params: {}): query.list.List<Device, unknown>;
  };
}

type CreateTable = (client: Synnax) => Table;

type Rules = typeof group.MEMBER_RULES;

/** The types that can sit in a group of the device tree. */
type GroupedType = {
  [T in group.MemberType]: Rules[T]["scope"] extends "device" ? T : never;
}[group.MemberType];

// A bus and a slave sit in no group. The rack is no device.
type DeviceType = Exclude<GroupedType, "rack"> | "can_bus" | "ethercat_slave";

const TABLES: Partial<Record<resource.Type, CreateTable>> = {
  can_bus: (client) => client.can.buses,
  ethercat_master: (client) => client.ethercat.masters,
  ethercat_slave: (client) => client.ethercat.slaves,
  http_server: (client) => client.http.servers,
  kafka_cluster: (client) => client.kafka.clusters,
  labjack_device: (client) => client.labjack.devices,
  logix_controller: (client) => client.logix.controllers,
  modbus_server: (client) => client.modbus.servers,
  mqtt_broker: (client) => client.mqtt.brokers,
  ni_chassis: (client) => client.ni.chassis,
  ni_device: (client) => client.ni.devices,
  opcua_server: (client) => client.opcua.servers,
  rtsp_camera: (client) => client.rtsp.cameras,
  serial_port: (client) => client.serial.ports,
  sift_environment: (client) => client.sift.environments,
  tcp_server: (client) => client.tcp.servers,
  udp_socket: (client) => client.udp.sockets,
  websocket_server: (client) => client.websocket.servers,
} satisfies Record<DeviceType, CreateTable>;

/** The types of the devices in the device tree. */
export const TYPES = Object.keys(TABLES) as resource.Type[];

// A module in a group shows there, and not in its chassis or master.
const parentOf = (d: Device): resource.ID => {
  if (d.group != null) return group.resourceID(d.group);
  if (d.chassis != null) return ni.chassis.resourceID(d.chassis);
  if (d.master != null) return ethercat.master.resourceID(d.master);
  return rack.resourceID(d.rack);
};

interface Watched {
  type: resource.Type;
  devices: query.Live<Device[]>;
}

const watch = (client: Synnax, ids: resource.ID[]): Watched[] =>
  [...Map.groupBy(ids, ({ type }) => type)].flatMap(([type, ofType]) => {
    const table = TABLES[type];
    if (table == null) return [];
    return [{ type, devices: table(client).watch(ofType.map(({ key }) => key)) }];
  });

const toNodes = (type: resource.Type, devices: Device[]): Tree.Hit[] =>
  devices.map((d) => ({ ...Tree.toResource(type)(d), parent: parentOf(d) }));

type RetrieveQuery = { ids: resource.ID[] };

/** Returns the devices with the IDs, each with the node that holds it in the tree. */
export const { useResult: useNodes } = Flux.createRetrieve<RetrieveQuery, Tree.Hit[]>({
  name: "devices",
  equal: deep.equal,
  retrieve: async ({ client, query: { ids } }) => {
    const nodes = await Promise.all(
      watch(client, ids).map(async ({ type, devices }) =>
        toNodes(type, await devices.retrieve()),
      ),
    );
    return nodes.flat();
  },
  onChange: ({ client, query: { ids } }, handler) => {
    const watched = watch(client, ids);
    const notify = () => handler(getCached(watched));
    const releases = watched.map(({ devices }) => devices.onChange(notify));
    return () => destructor.unwind(...releases);
  },
  getCached: ({ client, query: { ids } }) => getCached(watch(client, ids)),
});

const getCached = (watched: Watched[]): Tree.Hit[] | undefined => {
  const nodes: Tree.Hit[] = [];
  for (const { type, devices } of watched) {
    const cached = devices.getCached();
    if (!query.isLive(cached)) return undefined;
    nodes.push(...toNodes(type, cached));
  }
  return nodes;
};

interface WatchedList {
  type: resource.Type;
  devices: query.list.List<Device, unknown>;
}

const watchAll = (client: Synnax): WatchedList[] =>
  TYPES.flatMap((type) => {
    const table = TABLES[type];
    return table == null ? [] : [{ type, devices: table(client).watch({}) }];
  });

const toIDs = (type: resource.Type, devices: Device[]): resource.ID[] =>
  devices.map(({ key }) => ({ type, key }));

const getCachedIDs = (client: Synnax): resource.ID[] | undefined => {
  const ids: resource.ID[] = [];
  for (const { type, devices } of watchAll(client)) {
    const cached = devices.getCached();
    if (cached == null) return undefined;
    ids.push(...toIDs(type, cached.records));
  }
  return ids;
};

/**
 * Returns the ID of every device that the user can read. A search of the resources
 * stops at a limit, so it can miss some.
 */
export const { useResult: useIDs } = Flux.createRetrieve<{}, resource.ID[]>({
  name: "devices",
  equal: deep.equal,
  retrieve: async ({ client }) => {
    const ids = await Promise.all(
      watchAll(client).map(async ({ type, devices }) =>
        toIDs(type, (await devices.retrieve()).records),
      ),
    );
    return ids.flat();
  },
  onChange: ({ client }, handler) => {
    const notify = () => handler(getCachedIDs(client));
    const releases = watchAll(client).map(({ devices }) => devices.onChange(notify));
    return () => destructor.unwind(...releases);
  },
  getCached: ({ client }) => getCachedIDs(client),
});
