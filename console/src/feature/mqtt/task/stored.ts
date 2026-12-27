// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, icd, mqtt, type Synnax } from "@synnaxlabs/client";
import { caseconv, deep } from "@synnaxlabs/x";

import { sparkplugPropertiesKey } from "@/feature/mqtt/task/sparkplug";
import type { Task } from "@/platform/task";

const NAMESPACE = "spBv1.0/";

/**
 * The channels that a broker binds, in the shape that the task forms plan with: reads
 * by the key of a topic and message, or of a tag, then by pointer; and command channels
 * by the key of a topic and field, or of a tag. The whole message of a topic has the
 * key of an empty field.
 */
export interface StoredProperties {
  read: Record<string, Task.ReadChannelProps>;
  write: Record<string, channel.Key>;
  edge: Record<string, channel.Key>;
}

/** A broker with the channels it binds, as the task forms read it. */
export interface StoredBroker extends Pick<
  mqtt.broker.Broker,
  "key" | "name" | "rack"
> {
  properties: StoredProperties;
}

const plainKey = (topic: string, key: string): string => `${topic}#${key}`;

/** @returns the topic and key of a plain key, or null when key is not one. */
const parsePlain = (key: string): [string, string] | null => {
  const at = key.lastIndexOf("#");
  return at <= 0 ? null : [key.slice(0, at), key.slice(at + 1)];
};

interface ParsedTag {
  group: string;
  edgeNode: string;
  device: string;
  tag: string;
}

/** @returns the IDs of a tag key, or null when key is not one. A tag can hold "/". */
const parseTag = (key: string): ParsedTag | null => {
  if (!key.startsWith(NAMESPACE)) return null;
  const [group, edgeNode, device, ...tag] = key.slice(NAMESPACE.length).split("/");
  if (tag.length === 0 || group === "" || edgeNode === "") return null;
  return { group, edgeNode, device, tag: tag.join("/") };
};

type ParsedKey =
  { type: "plain"; topic: string; key: string } | ({ type: "sparkplug" } & ParsedTag);

/**
 * @returns the topic and key, or the tag IDs, of a key, or null when it names neither.
 * A plain topic can be in the Sparkplug B namespace, so a key that ends in the UUID of
 * a message or field is plain.
 */
const parseKey = (key: string): ParsedKey | null => {
  const plain = parsePlain(key);
  if (plain != null && icd.fieldKeyZ.safeParse(plain[1]).success)
    return { type: "plain", topic: plain[0], key: plain[1] };
  const tag = parseTag(key);
  if (tag != null) return { type: "sparkplug", ...tag };
  return plain == null ? null : { type: "plain", topic: plain[0], key: plain[1] };
};

/** @returns the key of the topic and message, or of the tag, that r reads. */
const readKey = (r: mqtt.broker.Read): string =>
  r.type === "plain" ? plainKey(r.topic, r.message) : sparkplugPropertiesKey(r);

/** @returns the channels that the broker binds, as the task forms read them. */
const storedOf = ({
  reads,
  writes,
  edgeCommands,
}: Pick<mqtt.broker.Broker, "reads" | "writes" | "edgeCommands">): StoredProperties => {
  const read: Record<string, Task.ReadChannelProps> = {};
  for (const r of reads) {
    const key = readKey(r);
    const pointer = r.type === "plain" ? r.pointer : "";
    read[key] ??= { channels: {} };
    read[key].channels[pointer] ??= r.channel;
  }
  const write: Record<string, channel.Key> = {};
  for (const w of writes) {
    const key =
      w.type === "sparkplug"
        ? sparkplugPropertiesKey(w)
        : plainKey(w.topic, w.type === "plain" ? w.field : "");
    write[key] ??= w.channel;
  }
  const edge: Record<string, channel.Key> = {};
  for (const e of edgeCommands)
    edge[sparkplugPropertiesKey({ ...e, device: "" })] ??= e.channel;
  return { read, write, edge };
};

/** @returns the broker with the channels that it binds, as the task forms read it. */
export const storedBrokerOf = (
  broker: Pick<
    mqtt.broker.Broker,
    "key" | "name" | "rack" | "reads" | "writes" | "edgeCommands"
  >,
): StoredBroker => ({
  key: broker.key,
  name: broker.name,
  rack: broker.rack,
  properties: storedOf(broker),
});

/**
 * @returns the bindings of stored. A binding with no channel and a key that names no
 * topic or tag are left out.
 */
export const bindingsOf = ({
  read,
  write,
  edge,
}: StoredProperties): Pick<mqtt.broker.Broker, "reads" | "writes" | "edgeCommands"> => {
  const reads: mqtt.broker.Read[] = [];
  for (const [key, { channels }] of Object.entries(read)) {
    const parsed = parseKey(key);
    if (parsed == null) continue;
    if (parsed.type === "sparkplug") {
      const ch = channels[""] ?? Object.values(channels)[0] ?? 0;
      if (ch !== 0) reads.push({ ...parsed, channel: ch });
      continue;
    }
    const { topic, key: message } = parsed;
    for (const [pointer, ch] of Object.entries(channels))
      if (ch !== 0) reads.push({ type: "plain", topic, message, pointer, channel: ch });
  }
  const writes: mqtt.broker.Write[] = [];
  for (const [key, ch] of Object.entries(write)) {
    if (ch === 0) continue;
    const parsed = parseKey(key);
    if (parsed?.type === "sparkplug") writes.push({ ...parsed, channel: ch });
    else if (parsed?.key === "")
      writes.push({ type: "message", topic: parsed.topic, channel: ch });
    else if (parsed != null)
      writes.push({
        type: "plain",
        topic: parsed.topic,
        field: parsed.key,
        channel: ch,
      });
  }
  const edgeCommands: mqtt.broker.EdgeCommand[] = [];
  for (const [key, ch] of Object.entries(edge)) {
    const tag = parseTag(key);
    if (tag != null && ch !== 0)
      edgeCommands.push({
        group: tag.group,
        edgeNode: tag.edgeNode,
        tag: tag.tag,
        channel: ch,
      });
  }
  return { reads, writes, edgeCommands };
};

/** @returns the broker with the key, with the channels that it binds. */
export const retrieveStored = async (
  client: Synnax,
  key: mqtt.broker.Key,
): Promise<StoredBroker> => storedBrokerOf(await client.mqtt.brokers.retrieve({ key }));

/**
 * Applies to target each key of after that differs from before, and each removal.
 * @returns the keys that it applied.
 */
const applyChanges = <V>(
  target: Record<string, V>,
  before: Record<string, V>,
  after: Record<string, V>,
): Set<string> => {
  const changed = new Set<string>();
  for (const [key, value] of Object.entries(after))
    if (!deep.equal(before[key], value)) {
      target[key] = value;
      changed.add(key);
    }
  for (const key of Object.keys(before))
    if (!(key in after)) {
      delete target[key];
      changed.add(key);
    }
  return changed;
};

type Bindings = Pick<mqtt.broker.Broker, "reads" | "writes" | "edgeCommands">;

/**
 * @returns the bindings that a broker that stores fresh holds after a deploy changes
 * its channels from before to after. The reads of each topic and message, or tag, that
 * the deploy leaves alone stay as fresh holds them, as another deploy can have changed
 * them.
 */
const nextBindings = (
  fresh: Bindings,
  before: StoredProperties,
  after: StoredProperties,
): Bindings => {
  const next = storedOf(fresh);
  const changed = applyChanges(next.read, before.read, after.read);
  applyChanges(next.write, before.write, after.write);
  applyChanges(next.edge, before.edge, after.edge);
  const bindings = bindingsOf(next);
  const reads = [
    ...fresh.reads.filter((r) => !changed.has(readKey(r))),
    ...bindings.reads.filter((r) => changed.has(readKey(r))),
  ];
  return { ...bindings, reads };
};

/**
 * Stores on the broker the channels that a deploy changed from before to the properties
 * of stored. It reads the broker again first, so it keeps what another deploy stored
 * since the form loaded.
 */
export const saveStored = async (
  client: Synnax,
  { key, properties }: StoredBroker,
  before: StoredProperties,
): Promise<void> => {
  if (deep.equal(before, properties)) return;
  const fresh = await client.mqtt.brokers.retrieve({ key });
  const bindings = nextBindings(fresh, before, properties);
  const actions: mqtt.broker.Action[] = [];
  // Paths and values take the snake_case form that the Core stores.
  const setIfChanged = (path: string, value: unknown[], stored: unknown[]): void => {
    if (!deep.equal(value, stored))
      actions.push(
        mqtt.broker.set({ path: [path], value: caseconv.camelToSnake(value) }),
      );
  };
  setIfChanged("reads", bindings.reads, fresh.reads);
  setIfChanged("writes", bindings.writes, fresh.writes);
  setIfChanged("edge_commands", bindings.edgeCommands, fresh.edgeCommands);
  if (actions.length > 0) await client.mqtt.brokers.dispatch(key, actions);
};
