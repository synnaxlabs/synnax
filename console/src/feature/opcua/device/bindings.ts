// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, opcua, rack, Synnax } from "@synnaxlabs/client";
import { caseconv } from "@synnaxlabs/x";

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

/** The read of each channel. */
const readsOf = ({ read }: Bindings): Map<channel.Key, Bound> =>
  new Map([
    ...Object.entries(read.channels).map(([node, channel]): [channel.Key, Bound] => [
      channel,
      { node, field: "", channel },
    ]),
    ...read.fields.map(({ nodeId, field, channel }): [channel.Key, Bound] => [
      channel,
      { node: nodeId, field, channel },
    ]),
  ]);

/** The write of each channel. */
const writesOf = ({ write }: Bindings): Map<channel.Key, Bound> =>
  new Map(
    Object.entries(write.channels).map(([node, channel]) => [
      channel,
      { node, field: "", channel },
    ]),
  );

interface Changes {
  /** The bindings of the channels that after binds and before does not. */
  bound: Bound[];
  /** The channels that before binds and after does not. */
  unbound: channel.Key[];
}

// The Core and the scan task rewrite the node ID of a binding, so a binding compares by
// its channel.
const changes = (
  before: Map<channel.Key, Bound>,
  after: Map<channel.Key, Bound>,
): Changes => ({
  bound: [...after.values()].filter(({ channel }) => !before.has(channel)),
  unbound: [...before.keys()].filter((ch) => !after.has(ch)),
});

/** Names its namespace by index, so only the scan task can resolve it. */
const isUnresolved = ({ node }: { node: string }): boolean =>
  /^ns=(?!0;)\d+;/i.test(node);

const remove = (list: string, ch: channel.Key): opcua.server.Action => ({
  type: "remove",
  remove: { path: [list], key: String(ch), guards: [] },
});

const insert = (
  list: string,
  value: opcua.server.Read | opcua.server.Write | opcua.server.Unresolved,
): opcua.server.Action => ({
  type: "insert",
  insert: { path: [list], value, guards: [] },
});

const writeTyped = async (
  client: Synnax,
  key: string,
  before: Bindings,
  after: Bindings,
): Promise<void> => {
  const reads = changes(readsOf(before), readsOf(after));
  const writes = changes(writesOf(before), writesOf(after));
  const boundReads = reads.bound.map(({ channel }) => channel);
  const indexes = new Map(
    (boundReads.length === 0 ? [] : await client.channels.retrieve(boundReads)).map(
      (ch) => [ch.key, ch.isIndex ? ch.key : ch.index],
    ),
  );
  const actions = [
    ...reads.unbound.flatMap((ch) => [remove("reads", ch), remove("unresolved", ch)]),
    ...writes.unbound.flatMap((ch) => [remove("writes", ch), remove("unresolved", ch)]),
    ...reads.bound.map((b) => {
      const read = { ...b, key: String(b.channel), index: indexes.get(b.channel) ?? 0 };
      return isUnresolved(read)
        ? insert("unresolved", { ...read, kind: "read" })
        : insert("reads", read);
    }),
    ...writes.bound.map(({ node, channel }) => {
      const write = { key: String(channel), node, channel };
      return isUnresolved(write)
        ? insert("unresolved", { ...write, kind: "write" })
        : insert("writes", write);
    }),
  ];
  if (actions.length > 0) await client.opcua.servers.dispatch(key, actions);
};

/** A task channel that reads a node, or a member of the node's structure value. */
export interface ReadSource {
  nodeId: string;
  field: string;
  /** The channel that the task holds for the source, or zero for none. */
  channel: channel.Key;
}

const findField = ({ read }: Bindings, { nodeId, field }: ReadSource) =>
  read.fields.find((f) => f.nodeId === nodeId && f.field === field);

/**
 * @returns the channel that the bindings bind to the source, or zero for none. The
 * channel of the source wins while the bindings hold it, as the Core and the scan task
 * can rewrite the node ID of a binding.
 */
export const readChannel = (bindings: Bindings, source: ReadSource): channel.Key => {
  const { read } = bindings;
  if (source.channel !== 0 && readsOf(bindings).has(source.channel))
    return source.channel;
  if (source.field !== "") return findField(bindings, source)?.channel ?? 0;
  return (
    read.channels[source.nodeId] ??
    read.channels[caseconv.snakeToCamel(source.nodeId)] ??
    0
  );
};

/** Binds the channel to the source in place, in place of the channel of the source. */
export const bindRead = (bindings: Bindings, source: ReadSource, key: channel.Key) => {
  const { read } = bindings;
  const { nodeId, field, channel } = source;
  Object.entries(read.channels).forEach(([node, ch]) => {
    if (ch === channel) delete read.channels[node];
  });
  read.fields = read.fields.filter((f) => f.channel !== channel);
  if (field === "") {
    read.channels[nodeId] = key;
    return;
  }
  const existing = findField(bindings, source);
  if (existing != null) existing.channel = key;
  else read.fields.push({ nodeId, field, channel: key });
};

/** A task channel that commands a node. */
export interface WriteSource {
  nodeId: string;
  /** The command channel that the task holds for the node, or zero for none. */
  cmdChannel: channel.Key;
}

/**
 * @returns the command channel that the bindings bind to the source, or zero for none.
 * The channel of the source wins while the bindings hold it, as the Core and the scan
 * task can rewrite the node ID of a binding.
 */
export const commandChannel = (
  bindings: Bindings,
  { nodeId, cmdChannel }: WriteSource,
): channel.Key => {
  const { channels } = bindings.write;
  if (cmdChannel !== 0 && writesOf(bindings).has(cmdChannel)) return cmdChannel;
  return channels[nodeId] ?? channels[caseconv.snakeToCamel(nodeId)] ?? 0;
};

/** Binds the channel to the source in place, in place of the channel of the source. */
export const bindCommand = (
  { write }: Bindings,
  { nodeId, cmdChannel }: WriteSource,
  key: channel.Key,
) => {
  Object.entries(write.channels).forEach(([node, ch]) => {
    if (ch === cmdChannel) delete write.channels[node];
  });
  write.channels[nodeId] = key;
};

/**
 * Retrieves the server that a task configures. Reads the typed server table when
 * `typedOPCUAServers` is on.
 * @throws {NotFoundError} if the server does not exist.
 */
export const retrieveTarget = FLAGS.typedOPCUAServers ? retrieveTyped : retrieveGeneric;

/**
 * Writes the bindings that changed from before to after. Writes the typed server table
 * when `typedOPCUAServers` is on. There, a binding compares by its channel, a write
 * keeps the bindings that another write stored since before, and a binding whose node
 * ID names its namespace by index waits in the unresolved list for the scan task.
 * @throws {NotFoundError} if the server does not exist.
 */
export const writeBindings = FLAGS.typedOPCUAServers ? writeTyped : writeGeneric;
