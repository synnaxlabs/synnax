// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, opcua, Synnax } from "@synnaxlabs/client";
import { caseconv } from "@synnaxlabs/x";

import { commandTimeout, readNodeTimeout } from "@/feature/opcua/device/commandTimeout";
import { use } from "@/feature/opcua/device/queries";
import type { ScanTarget } from "@/feature/opcua/device/scanCommand";
import { type Device, type Properties, SCHEMAS } from "@/feature/opcua/device/types";
import {
  commandTimeout as serverCommandTimeout,
  readNodeTimeout as serverReadNodeTimeout,
} from "@/feature/opcua/server/command";
import { use as useServer } from "@/feature/opcua/server/queries";
import { FLAGS } from "@/flags";
import { Device as PlatformDevice } from "@/platform/device";

/** A channel bound to a node, or to a member of the node's structure value. */
export interface ReadBinding {
  node: string;
  /** The path of the member, or empty for the whole node. */
  field: string;
  channel: channel.Key;
}

/** A command channel bound to a node. */
export interface WriteBinding {
  node: string;
  channel: channel.Key;
}

/** The channels that a server binds to its nodes. */
export interface Bindings {
  /** The index channels of the reads. */
  indexes: channel.Key[];
  reads: ReadBinding[];
  writes: WriteBinding[];
}

/** An OPC UA server that a task configures, with the channels bound to its nodes. */
export interface Target extends ScanTarget {
  configured: boolean;
  bindings: Bindings;
}

const fromProperties = ({ read, write }: Properties): Bindings => ({
  indexes: read.indexes,
  reads: [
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
  ],
  writes: Object.entries(write.channels).map(([node, channel]) => ({ node, channel })),
});

const toProperties = ({
  indexes,
  reads,
  writes,
}: Bindings): Pick<Properties, "read" | "write"> => ({
  read: {
    indexes,
    channels: Object.fromEntries(
      reads.filter(({ field }) => field === "").map((b) => [b.node, b.channel]),
    ),
    fields: reads
      .filter(({ field }) => field !== "")
      .map(({ node, field, channel }) => ({ nodeId: node, field, channel })),
  },
  write: { channels: Object.fromEntries(writes.map((b) => [b.node, b.channel])) },
});

const fromDevice = ({ key, name, rack, configured, properties }: Device): Target => ({
  key,
  name,
  rack,
  configured: configured ?? false,
  bindings: fromProperties(properties),
  commandTimeout: commandTimeout(properties.connection),
  readNodeTimeout: readNodeTimeout(properties.connection),
});

const retrieveGeneric = async (client: Synnax, key: string): Promise<Target> =>
  fromDevice(await client.devices.retrieve({ key, schemas: SCHEMAS }));

const writeGeneric = async (
  client: Synnax,
  key: string,
  before: Bindings,
  after: Bindings,
): Promise<void> => {
  const { properties } = await client.devices.retrieve({ key, schemas: SCHEMAS });
  await PlatformDevice.setProperties(
    client,
    { key, properties: { ...properties, ...toProperties(after) } },
    { ...properties, ...toProperties(before) },
    SCHEMAS,
  );
};

const toBindings = ({ reads, writes, unresolved }: opcua.server.Server): Bindings => {
  const allReads = [
    ...reads,
    ...unresolved.flatMap((b) => (b.kind === "read" ? [b] : [])),
  ];
  return {
    indexes: [...new Set(allReads.map(({ index }) => index))],
    reads: allReads.map(({ node, field, channel }) => ({ node, field, channel })),
    writes: [
      ...writes,
      ...unresolved.flatMap((b) => (b.kind === "write" ? [b] : [])),
    ].map(({ node, channel }) => ({ node, channel })),
  };
};

const fromServer = (server: opcua.server.Server): Target => ({
  key: server.key,
  name: server.name,
  rack: server.rack,
  configured: true,
  bindings: toBindings(server),
  connection: server.connection,
  commandTimeout: serverCommandTimeout(server.connection),
  readNodeTimeout: serverReadNodeTimeout(server.connection),
});

const retrieveTyped = async (client: Synnax, key: string): Promise<Target> =>
  fromServer(await client.opcua.servers.retrieve({ key }));

interface Changes<B extends WriteBinding> {
  /** The bindings of the channels that after binds and before does not. */
  bound: B[];
  /** The channels that before binds and after does not. */
  unbound: channel.Key[];
}

// The Core and the scan task rewrite the node ID of a binding, so a binding compares by
// its channel.
const changes = <B extends WriteBinding>(before: B[], after: B[]): Changes<B> => {
  const held = new Set(before.map(({ channel }) => channel));
  const kept = new Set(after.map(({ channel }) => channel));
  return {
    bound: after.filter(({ channel }) => !held.has(channel)),
    unbound: [...held].filter((ch) => !kept.has(ch)),
  };
};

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
  const reads = changes(before.reads, after.reads);
  const writes = changes(before.writes, after.writes);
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

const CORE_NAMESPACE = "http://opcfoundation.org/UA/";

const normalizeIdentifier = (body: string): string => {
  if (body.length < 3 || body[1] !== "=") return body;
  const type = body[0].toLowerCase();
  const identifier = body.slice(2);
  if (type === "i" && /^\d+$/.test(identifier)) return `i=${Number(identifier)}`;
  if (type === "g") return `g=${identifier.toLowerCase()}`;
  return `${type}=${identifier}`;
};

// The form that the Core stores a node ID in: no namespace for namespace 0, nsu=<uri>
// for a namespace URI, and ns=<index> only while the binding is unresolved.
const normalizeNode = (id: string): string => {
  const cut = id.indexOf(";");
  const prefix = cut === -1 ? "" : id.slice(0, cut).toLowerCase();
  const body = normalizeIdentifier(id.slice(cut + 1));
  if (prefix.startsWith("nsu=")) {
    const uri = decodeURIComponent(id.slice(4, cut));
    if (uri === CORE_NAMESPACE) return body;
    return `nsu=${uri.replaceAll("%", "%25").replaceAll(";", "%3B")};${body}`;
  }
  if (prefix.startsWith("ns=") && /^\d+$/.test(prefix.slice(3))) {
    const index = Number(prefix.slice(3));
    return index === 0 ? body : `ns=${index};${body}`;
  }
  return normalizeIdentifier(id);
};

// A generic device stores its node IDs as record keys, which the Core camel-cases.
const isNode = FLAGS.typedOPCUAServers
  ? (stored: string, id: string): boolean => normalizeNode(stored) === normalizeNode(id)
  : (stored: string, id: string): boolean =>
      stored === id || stored === caseconv.snakeToCamel(id);

/** A task channel that reads a node, or a member of the node's structure value. */
export interface ReadSource {
  nodeId: string;
  field: string;
  /** The channel that the task holds for the source, or zero for none. */
  channel: channel.Key;
}

const isReadOf =
  ({ nodeId, field }: ReadSource) =>
  (b: ReadBinding): boolean =>
    b.field === field && isNode(b.node, nodeId);

/**
 * @returns the channel that the bindings bind to the source, or zero for none. The
 * channel of the source wins while the bindings hold it, as the Core and the scan task
 * can rewrite the node ID of a binding.
 */
export const readChannel = ({ reads }: Bindings, source: ReadSource): channel.Key => {
  if (source.channel !== 0 && reads.some(({ channel }) => channel === source.channel))
    return source.channel;
  return reads.find(isReadOf(source))?.channel ?? 0;
};

/**
 * Binds the channel to the source in place, in place of the channel of the source and
 * of the channel bound to its node.
 */
export const bindRead = (bindings: Bindings, source: ReadSource, key: channel.Key) => {
  const matches = isReadOf(source);
  bindings.reads = bindings.reads.filter(
    (b) => b.channel !== source.channel && !matches(b),
  );
  bindings.reads.push({ node: source.nodeId, field: source.field, channel: key });
};

/** A task channel that commands a node. */
export interface WriteSource {
  nodeId: string;
  /** The command channel that the task holds for the node, or zero for none. */
  cmdChannel: channel.Key;
}

const isWriteOf =
  ({ nodeId }: WriteSource) =>
  (b: WriteBinding): boolean =>
    isNode(b.node, nodeId);

/**
 * @returns the command channel that the bindings bind to the source, or zero for none.
 * The channel of the source wins while the bindings hold it, as the Core and the scan
 * task can rewrite the node ID of a binding.
 */
export const commandChannel = (
  { writes }: Bindings,
  source: WriteSource,
): channel.Key => {
  const { cmdChannel } = source;
  if (cmdChannel !== 0 && writes.some(({ channel }) => channel === cmdChannel))
    return cmdChannel;
  return writes.find(isWriteOf(source))?.channel ?? 0;
};

/**
 * Binds the channel to the source in place, in place of the channel of the source and
 * of the channel bound to its node.
 */
export const bindCommand = (
  bindings: Bindings,
  source: WriteSource,
  key: channel.Key,
) => {
  const matches = isWriteOf(source);
  bindings.writes = bindings.writes.filter(
    (b) => b.channel !== source.cmdChannel && !matches(b),
  );
  bindings.writes.push({ node: source.nodeId, channel: key });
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

const useGeneric = ({ key }: { key: string }): Target => fromDevice(use({ key }));

const useTyped = ({ key }: { key: string }): Target => fromServer(useServer({ key }));

/**
 * The server with the key. Suspends until it resolves. Reads the typed server table
 * when `typedOPCUAServers` is on.
 */
export const useTarget = FLAGS.typedOPCUAServers ? useTyped : useGeneric;
