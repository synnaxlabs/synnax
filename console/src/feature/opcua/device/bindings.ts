// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, opcua, type rack, type Synnax } from "@synnaxlabs/client";
import { patch } from "@synnaxlabs/x";

import { type Properties, SCHEMAS } from "@/feature/opcua/device/types";
import { FLAGS } from "@/flags";
import { Device as PlatformDevice } from "@/platform/device";

/** The channels that a server binds to its nodes, in the shape of device properties. */
export type Bindings = Pick<Properties, "read" | "write">;

/** An OPC UA server that a task configures, with the channels bound to its nodes. */
export interface Target {
  key: string;
  name: string;
  rack: rack.Key;
  bindings: Bindings;
}

const retrieveGeneric = async (client: Synnax, key: string): Promise<Target> => {
  const { name, rack, properties } = await client.devices.retrieve({
    key,
    schemas: SCHEMAS,
  });
  return {
    key,
    name,
    rack,
    bindings: { read: properties.read, write: properties.write },
  };
};

const writeGeneric = async (
  client: Synnax,
  key: string,
  before: Bindings,
  after: Bindings,
): Promise<void> => {
  const { properties } = await client.devices.retrieve({ key, schemas: SCHEMAS });
  await PlatformDevice.setProperties(
    client,
    { key, properties: { ...properties, ...after } },
    { ...properties, ...before },
    SCHEMAS,
  );
};

type Bound = Pick<opcua.server.Read, "node" | "field" | "channel">;

const toBindings = ({ reads, writes, unresolved }: opcua.server.Server): Bindings => {
  const allReads = [
    ...reads,
    ...unresolved.flatMap((b) => (b.kind === "read" ? [b] : [])),
  ];
  const allWrites = [
    ...writes,
    ...unresolved.flatMap((b) => (b.kind === "write" ? [b] : [])),
  ];
  return {
    read: {
      indexes: [...new Set(allReads.map(({ index }) => index))],
      channels: Object.fromEntries(
        allReads.filter(({ field }) => field === "").map((b) => [b.node, b.channel]),
      ),
      fields: allReads
        .filter(({ field }) => field !== "")
        .map(({ node, field, channel }) => ({ nodeId: node, field, channel })),
    },
    write: {
      channels: Object.fromEntries(
        allWrites.map(({ node, channel }) => [node, channel]),
      ),
    },
  };
};

const retrieveTyped = async (client: Synnax, key: string): Promise<Target> => {
  const server = await client.opcua.servers.retrieve({ key });
  return { key, name: server.name, rack: server.rack, bindings: toBindings(server) };
};

/** The read of each node and field. */
const readsOf = ({ read }: Bindings): Map<string, Bound> =>
  new Map(
    [
      ...Object.entries(read.channels).map(([node, channel]) => ({
        node,
        field: "",
        channel,
      })),
      ...read.fields.map(({ nodeId, field, channel }) => ({
        node: nodeId,
        field,
        channel,
      })),
    ].map((b) => [JSON.stringify([b.node, b.field]), b]),
  );

/** The write of each node. */
const writesOf = ({ write }: Bindings): Map<string, Bound> =>
  new Map(
    Object.entries(write.channels).map(([node, channel]) => [
      node,
      { node, field: "", channel },
    ]),
  );

interface Changes {
  /** The bindings that after holds and before does not. */
  bound: Bound[];
  /** The channels whose bindings before holds and after does not. */
  unbound: channel.Key[];
}

const changes = (before: Map<string, Bound>, after: Map<string, Bound>): Changes => ({
  bound: [...after]
    .filter(([k, b]) => before.get(k)?.channel !== b.channel)
    .map(([, b]) => b),
  unbound: [...before]
    .filter(([k, b]) => after.get(k)?.channel !== b.channel)
    .map(([, b]) => b.channel),
});

/** Names its namespace by index, so only the scan task can resolve it. */
const isUnresolved = ({ node }: { node: string }): boolean =>
  /^ns=(?!0;)\d+;/i.test(node);

const toUnresolvedRead = (read: opcua.server.Read): opcua.server.Unresolved => ({
  ...read,
  kind: "read",
});

const toUnresolvedWrite = (write: opcua.server.Write): opcua.server.Unresolved => ({
  ...write,
  kind: "write",
});

const writeTyped = async (
  client: Synnax,
  key: string,
  before: Bindings,
  after: Bindings,
): Promise<void> => {
  const reads = changes(readsOf(before), readsOf(after));
  const writes = changes(writesOf(before), writesOf(after));
  const replaced = new Set([
    ...reads.unbound,
    ...writes.unbound,
    ...reads.bound.map(({ channel }) => channel),
    ...writes.bound.map(({ channel }) => channel),
  ]);
  if (replaced.size === 0) return;
  const stored = await client.opcua.servers.retrieve({ key });
  const indexes = new Map(
    (await client.channels.retrieve(reads.bound.map(({ channel }) => channel))).map(
      (ch) => [ch.key, ch.isIndex ? ch.key : ch.index],
    ),
  );
  const newReads = reads.bound.map((b): opcua.server.Read => ({
    ...b,
    key: String(b.channel),
    index: indexes.get(b.channel) ?? 0,
  }));
  const newWrites = writes.bound.map(({ node, channel }): opcua.server.Write => ({
    key: String(channel),
    node,
    channel,
  }));
  const kept = ({ channel }: { channel: channel.Key }) => !replaced.has(channel);
  const next: opcua.server.Server = {
    ...stored,
    reads: [...stored.reads.filter(kept), ...newReads.filter((b) => !isUnresolved(b))],
    writes: [
      ...stored.writes.filter(kept),
      ...newWrites.filter((b) => !isUnresolved(b)),
    ],
    unresolved: [
      ...stored.unresolved.filter(kept),
      ...newReads.filter(isUnresolved).map(toUnresolvedRead),
      ...newWrites.filter(isUnresolved).map(toUnresolvedWrite),
    ],
  };
  const schema = opcua.server.serverZ;
  await client.opcua.servers.dispatch(
    key,
    patch
      .diff(schema, stored, next)
      .map((a) => patch.camelToSnake(a, { schema, data: stored })),
  );
};

/**
 * Retrieves the server that a task configures. Reads the typed server table when
 * `typedOPCUAServers` is on.
 * @throws {NotFoundError} if the server does not exist.
 */
export const retrieveTarget = FLAGS.typedOPCUAServers ? retrieveTyped : retrieveGeneric;

/**
 * Writes the bindings that changed from before to after, and keeps the bindings that
 * another write stored since before. Writes the typed server table when
 * `typedOPCUAServers` is on. There, a binding whose node ID names its namespace by
 * index waits in the unresolved list for the scan task, and a write to the same list
 * that lands between the retrieve and the set is lost, as the set replaces the list.
 * @throws {NotFoundError} if the server does not exist.
 */
export const writeBindings = FLAGS.typedOPCUAServers ? writeTyped : writeGeneric;
