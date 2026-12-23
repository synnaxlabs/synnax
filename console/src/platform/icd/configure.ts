// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type icd, type Synnax, ValidationError } from "@synnaxlabs/client";
import { DataType, primitive } from "@synnaxlabs/x";

import { bindingDataType, converts, defaultDataType } from "@/platform/icd/dataType";
import { kindOf } from "@/platform/icd/inferred";
import {
  type Field,
  givesTime,
  type Messages,
  readFields,
  type ReadSource,
  storedKey,
} from "@/platform/icd/read";
import { Task } from "@/platform/task";

/** @returns a message that the source reads, from the source's own ICD. */
export const messageOf = (
  messages: Messages,
  source: ReadSource,
  read: number,
): icd.Message | undefined =>
  messages
    .get(source.icd)
    ?.find(({ key }) => key === source.messages.at(read)?.message);

/** A message that a source reads, with the fields that the task reads of it. */
export interface BoundMessage<S extends ReadSource> {
  source: S;
  /** The index of the message in the source's reads. */
  read: number;
  message: icd.Message;
  fields: Field[];
}

/**
 * @param name - Names the source in an error, such as its topic.
 * @returns a message that the source reads, with the fields that the task reads of it.
 * @throws {ValidationError} if the task cannot read the message.
 */
export const boundMessage = <S extends ReadSource>(
  messages: Messages,
  source: S,
  read: number,
  name: string,
): BoundMessage<S> => {
  const message = messageOf(messages, source, read);
  if (message == null) throw new ValidationError(`The message of ${name} is missing`);
  const where = source.messages.length > 1 ? `${message.name} of ${name}` : name;
  const readMessage = source.messages[read];
  const fields = readFields<Field>(message.payload.fields, readMessage);
  const time = message.payload.fields.find(({ key }) => key === readMessage.time);
  if (time != null && !givesTime(time))
    throw new ValidationError(
      `In ${where}, the time field ${time.name} must be a timestamp field with no constant default`,
    );
  if (fields.length === 0)
    throw new ValidationError(`The task reads no fields of ${where}`);
  return { source, read, message, fields };
};

/** @returns the name, after its prefix, of the channel of each field of a message. */
const channelNames = ({ fields }: BoundMessage<ReadSource>): string[] =>
  fields.map(({ name }) => channel.escapeInvalidName(name));

// A JSON message tells its kind by the field that only it holds. A text or binary
// message has no such field, so its name tells it.
const kindOfMessage = ({ name, payload }: icd.Message): string | undefined => {
  if (payload.format !== "json") return name;
  return payload.match?.type === "present" ? kindOf(payload.match.pointer) : undefined;
};

/** A field that a message reads, with the binding that deploying writes for it. */
export interface MessageField extends Task.ReadChannelField {
  binding: icd.ReadBinding;
}

/** The channels that deploying gives the fields that a message reads. */
export interface MessagePlan {
  /** The key of the time field, if the message has one. */
  time?: string;
  fields: MessageField[];
  channels: Task.ReadChannelPlan;
}

/**
 * @returns the channel that each field of a message binds once deployed, by field key,
 * other than the ones that deploying creates.
 */
export const keptChannels = ({ channels }: MessagePlan): Record<string, channel.Key> =>
  channels.channels;

/**
 * @returns the name of the channel that deploying creates for the field with key, or
 * undefined when the field keeps a channel.
 */
export const newChannelName = (
  { channels }: MessagePlan,
  key: string,
): string | undefined => Task.newChannelName(channels, key);

/** @returns the channels that the message binds. */
const boundChannels = ({ source, read }: BoundMessage<ReadSource>): Set<channel.Key> =>
  new Set(source.messages[read].bindings.map(({ channel }) => channel));

/**
 * @returns the message that keeps each index channel of an older release, by the key of
 * the index, as the Core refuses an index that two messages write. A message that binds
 * the index comes first, then the first message with a channel on it.
 */
const indexOwners = <B extends BoundMessage<ReadSource>>(
  planner: Task.Planner,
  bound: B[],
): Map<channel.Key, B> => {
  const owners = new Map<channel.Key, B>();
  const held = bound.map((b) => ({
    b,
    channels: [...boundChannels(b)].map((key) => planner.retrieve(key)),
  }));
  const own = (index: channel.Key, b: B) => {
    if (index !== 0 && !owners.has(index)) owners.set(index, b);
  };
  held.forEach(({ b, channels }) =>
    channels.forEach((ch) => ch?.isIndex && own(ch.key, b)),
  );
  held.forEach(({ b, channels }) => channels.forEach((ch) => own(ch?.index ?? 0, b)));
  return owners;
};

/**
 * Plans the channel of each field of a message: the one it has, the one stored for the
 * field, or a new one of the binding's data type. A channel that is gone or no longer
 * suits its field is replaced, and leaves the stored channels. A channel on an index
 * that another message keeps stays with that message. Changes neither bound nor props.
 *
 * @param planner - Reads for every source that the task plans, and names their new
 * channels.
 * @param prefix - The prefix of the names of the channels it creates.
 * @param props - What the device stores for the message.
 * @param written - The channels that bindings write.
 * @param owners - The message that keeps each index channel.
 * @param reads - The messages that the task reads. When another message of the source
 * names a channel the same, a new channel takes the kind of its message, such as
 * `plant_pump_code_ts`, or the name of a text or binary message.
 */
const planMessage = (
  planner: Task.Planner,
  bound: BoundMessage<ReadSource>,
  prefix: string,
  props: Task.ReadChannelProps | undefined,
  written: ReadonlySet<channel.Key>,
  owners: ReadonlyMap<channel.Key, BoundMessage<ReadSource>>,
  reads: readonly BoundMessage<ReadSource>[],
): MessagePlan => {
  const { source, read: r, message, fields } = bound;
  const read = source.messages[r];
  const clashes = new Set(
    reads.filter((b) => b.source === source && b.read !== r).flatMap(channelNames),
  );
  const kind = kindOfMessage(message);
  const kindPrefix =
    kind == null ? prefix : `${prefix}_${channel.escapeInvalidName(kind)}`;
  const own = boundChannels(bound);
  const elsewhere = new Set(
    [...written]
      .map((key) => planner.retrieve(key)?.index ?? 0)
      .filter(primitive.isNonZero),
  );
  /** Whether another writer keeps the index that ch sits on. */
  const isLost = ({ index }: channel.Channel): boolean =>
    index !== 0 && (owners.get(index) ?? bound) !== bound;
  const held = { ...props?.channels };
  const current = fields.map((f) => {
    const binding = read.bindings.find(({ field }) => field === f.key) ?? {
      field: f.key,
      channel: 0,
    };
    const stored = planner.retrieve(held[storedKey(f)] ?? 0);
    // A field that takes back an index channel would time the channels on it. The
    // message that keeps an index takes back a channel on it from any other message.
    const free =
      stored != null &&
      !stored.isIndex &&
      !own.has(stored.key) &&
      (stored.index !== 0 && owners.has(stored.index)
        ? !isLost(stored)
        : !written.has(stored.key) && !elsewhere.has(stored.index));
    return {
      f,
      binding,
      ch: planner.retrieve(binding.channel),
      stored: free ? stored : null,
    };
  });
  const time = message.payload.fields.some(({ key }) => key === read.time)
    ? read.time
    : undefined;
  // A message stores every field when it has a time field, a stored channel, or a
  // fixed-density field that needs a new channel. Else it streams them.
  const stores =
    time != null ||
    current.some(({ f, binding, ch, stored }) => {
      const reused = binding.channel === 0 ? stored : ch;
      if (reused != null && !reused.virtual) return true;
      if (reused != null && converts(f, reused.dataType.toString())) return false;
      return !new DataType(defaultDataType(f)).isVariable;
    });
  // An edit of the field's kind since the last deploy, or a streamed field that the
  // message now stores, needs a new channel.
  const suits = (f: Field, ch: channel.Channel | null): boolean =>
    ch != null &&
    converts(f, ch.dataType.toString()) &&
    !(stores && ch.virtual) &&
    !isLost(ch) &&
    // A default would give the channels on the index one time for each sample.
    !(ch.isIndex && !givesTime(f));
  const planned = current.map(({ f, binding, ch, stored }): MessageField => {
    const { dataType: named, ...unTyped } = binding;
    const dataType =
      named != null && named !== "" && converts(f, named) ? named : undefined;
    const keeps = suits(f, ch);
    if (!suits(f, stored) && !(keeps && held[storedKey(f)] === ch?.key))
      delete held[storedKey(f)];
    const name = channel.escapeInvalidName(f.name);
    return {
      key: f.key,
      pointer: storedKey(f),
      name: `${clashes.has(name) ? kindPrefix : prefix}_${name}`,
      dataType: bindingDataType({ dataType }, f),
      channel: keeps ? binding.channel : 0,
      replaces: keeps || ch == null || isLost(ch) ? 0 : ch.key,
      binding: dataType == null ? unTyped : { ...unTyped, dataType },
    };
  });
  const channels = Task.planReadChannels({
    planner,
    props: props == null ? undefined : { channels: held },
    fields: planned,
    namePrefix: prefix,
    virtual: () => !stores,
  });
  return { time, fields: planned, channels };
};

/**
 * @returns the channels that the bindings of sources write, and also. A disabled source
 * counts: it keeps its bindings for when it is enabled again, and the Core refuses a
 * channel that two enabled bindings write.
 */
export const writtenChannels = (
  sources: readonly Pick<ReadSource, "messages">[],
  also: readonly channel.Key[] = [],
): Set<channel.Key> => {
  const written = new Set([
    ...sources.flatMap(({ messages }) =>
      messages.flatMap(({ bindings }) => bindings.map((b) => b.channel)),
    ),
    ...also,
  ]);
  written.delete(0);
  return written;
};

/**
 * Plans the channels of each message of bound, in deploy order with one planner. A
 * message plans with the channels that earlier ones keep added to written, so no two
 * messages write one channel.
 *
 * @param prefixOf - Returns the prefix of the names of the channels of a message.
 * @param propsOf - Returns what the device stores for a message.
 */
export const planMessages = <B extends BoundMessage<ReadSource>>(
  planner: Task.Planner,
  bound: B[],
  written: Set<channel.Key>,
  prefixOf: (b: B) => string,
  propsOf: (b: B) => Task.ReadChannelProps | undefined,
): MessagePlan[] => {
  const owners = indexOwners(planner, bound);
  return bound.map((b) => {
    const plan = planMessage(
      planner,
      b,
      prefixOf(b),
      propsOf(b),
      written,
      owners,
      bound,
    );
    Object.values(keptChannels(plan)).forEach((ch) => written.add(ch));
    return plan;
  });
};

/**
 * Gives each field that a message reads its channel, as plan plans it. Rewrites the
 * read of the source in place. When a create fails, the read binds each channel created
 * before the failure, and each other field keeps its binding.
 *
 * @param plan - The plan of planMessage for bound.
 */
export const applyMessage = async (
  client: Synnax,
  { source, read: r }: BoundMessage<ReadSource>,
  { time, fields, channels }: MessagePlan,
  stored?: Task.StoredChannels,
): Promise<void> => {
  let failed = true;
  try {
    await Task.applyReadChannels(client, channels, fields, stored);
    failed = false;
  } finally {
    source.messages[r] = {
      message: source.messages[r].message,
      time,
      bindings: fields.map(({ channel, binding }) => ({
        ...binding,
        channel: failed && channel === 0 ? binding.channel : channel,
      })),
    };
  }
};
