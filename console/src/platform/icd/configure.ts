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
  fillsOnRead,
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

/**
 * @returns the name of the channel of each field that a message reads, after its
 * prefix, and the name of a new index of arrival times when it reads no time field.
 */
const channelNames = ({ source, read, fields }: BoundMessage<ReadSource>): string[] => {
  const names = fields.map(({ name }) => channel.escapeInvalidName(name));
  const timed = fields.some(({ key }) => key === source.messages[read].time);
  return timed ? names : [...names, Task.ARRIVAL_NAME];
};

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
 * Plans the channel of each field that a message reads: the one it has, the one stored
 * for the field, or a new one of the binding's data type. A channel that is gone or no
 * longer suits its field is replaced, and leaves the stored channels. Changes neither
 * bound nor props.
 *
 * @param planner - Reads for every source that the task plans, and names their new
 * channels.
 * @param prefix - The prefix of the names of the channels it creates.
 * @param props - What the device stores for the message.
 * @param written - The channels that bindings write. When another message writes one,
 * its index and every channel on it are replaced. A channel that props store on an
 * index that the message's own bindings write is lent: the message keeps the index,
 * and its field takes the channel back.
 * @param reads - The messages that the task reads. When another message of the source
 * names a channel the same, a new channel takes the kind of its message, such as
 * `plant_pump_code_ts`, or the name of a text or binary message.
 */
const planMessage = (
  planner: Task.Planner,
  { source, read: r, message, fields }: BoundMessage<ReadSource>,
  prefix: string,
  props?: Task.ReadChannelProps,
  written: ReadonlySet<channel.Key> = new Set(),
  reads: readonly BoundMessage<ReadSource>[] = [],
): MessagePlan => {
  const read = source.messages[r];
  const clashes = new Set(
    reads.filter((b) => b.source === source && b.read !== r).flatMap(channelNames),
  );
  const kind = kindOfMessage(message);
  const kindPrefix =
    kind == null ? prefix : `${prefix}_${channel.escapeInvalidName(kind)}`;
  const prefixOf = (name: string): string => (clashes.has(name) ? kindPrefix : prefix);
  const held = { ...props?.channels };
  const bindingOf = (f: Field): icd.ReadBinding =>
    read.bindings.find(({ field }) => field === f.key) ?? { field: f.key, channel: 0 };
  const own = new Set(read.bindings.map(({ channel }) => channel));
  const elsewhere = [...written].filter((key) => !own.has(key));
  const retrieve = (keys: channel.Key[]): channel.Channel[] =>
    keys.map((key) => planner.retrieve(key)).filter((ch) => ch != null);
  const bound = elsewhere.length === 0 ? [] : retrieve([...elsewhere, ...own]);
  const live = new Map(
    retrieve([...own, ...Object.values(held)]).map((ch) => [ch.key, ch]),
  );
  const indexOf = (ch: channel.Channel): channel.Key =>
    ch.isIndex ? ch.key : ch.index;
  const ownIndexes = new Set(
    bound
      .filter((ch) => own.has(ch.key))
      .map(indexOf)
      .filter(primitive.isNonZero),
  );
  const stored = new Set(Object.values(props?.channels ?? {}));
  const lent = (ch: channel.Channel): boolean =>
    !own.has(ch.key) && stored.has(ch.key) && ownIndexes.has(indexOf(ch));
  // The message that wrote the index keeps it, and the one that borrowed its channel
  // moves.
  const taken = new Set(
    bound
      .filter((ch) => !own.has(ch.key) && !lent(ch))
      .map(indexOf)
      .filter(primitive.isNonZero),
  );
  const lentKeys = new Set(bound.filter(lent).map(({ key }) => key));
  // The Core refuses a channel that two bindings write, and an index that two messages
  // write.
  for (const f of fields) {
    const key = held[storedKey(f)];
    if (bindingOf(f).channel === 0 && written.has(key) && !lentKeys.has(key))
      delete held[storedKey(f)];
  }
  const reused = fields.map((f) => bindingOf(f).channel || (held[storedKey(f)] ?? 0));
  const storedKeys = fields.map((f) => held[storedKey(f)] ?? 0);
  const onTaken = (ch: channel.Channel): boolean =>
    taken.has(ch.key) || taken.has(ch.index);
  for (const [at, key] of Object.entries(held)) {
    const ch = live.get(key);
    if (ch != null && onTaken(ch)) delete held[at];
  }
  const timeAt = fields.findIndex(({ key }) => key === read.time);
  // The channel of the time field decides if the message takes a new index of arrival
  // times, so the plan reads its name before that channel loads.
  if (timeAt >= 0)
    planner.readNames([`${prefixOf(Task.ARRIVAL_NAME)}_${Task.ARRIVAL_NAME}`]);
  const timeChannel = timeAt < 0 ? undefined : live.get(reused[timeAt]);
  // A time field keeps a live data channel that fits it, and then plans as any other
  // field: the message takes its index as a message with no time field does.
  const timeKeepsData =
    timeChannel != null &&
    !timeChannel.isIndex &&
    !timeChannel.virtual &&
    !onTaken(timeChannel) &&
    converts(fields[timeAt], timeChannel.dataType.toString());
  // The field whose channel is the index of the message.
  const index = timeAt < 0 || timeKeepsData ? undefined : fields[timeAt].key;
  // The device stores no index, so the message keeps the index of its stored channels,
  // read before the plan drops a stale one.
  const heldIndex =
    props?.index ??
    Object.values(props?.channels ?? {})
      .map((key) => live.get(key))
      .map((ch) => (ch == null ? 0 : indexOf(ch)))
      .find(primitive.isNonZero);
  const storedIndex =
    heldIndex == null || taken.has(heldIndex) ? undefined : heldIndex;
  // A message stores every field on one index when it has an index field, a stored
  // channel, or a fixed-density field that needs a new channel. Else it streams them.
  const indexed =
    index != null ||
    fields.some((f, i) => {
      const ch = live.get(reused[i]);
      if (ch != null && !ch.virtual) return true;
      if (ch != null && converts(f, ch.dataType.toString())) return false;
      return !new DataType(defaultDataType(f)).isVariable;
    });
  // A field other than the time field keeps an index channel that its own binding
  // writes and no other message writes, and times the channels on that index. One that
  // the device only stores for the field gets a data channel, or it would time the
  // message by a field that the form does not show. The Core refuses one with a
  // constant default.
  const timesIndex = (f: Field, ch: channel.Channel): boolean =>
    ch.isIndex &&
    bindingOf(f).channel === ch.key &&
    !onTaken(ch) &&
    !("type" in f && f.type === "timestamp" && fillsOnRead(f));
  // An edit of the field's kind or index role since the last deploy, or a streamed
  // field that the message now stores, needs a new channel.
  const stale = (f: Field, ch?: channel.Channel): ch is channel.Channel =>
    ch != null &&
    (!converts(f, ch.dataType.toString()) ||
      (ch.isIndex !== (f.key === index) && !timesIndex(f, ch)) ||
      (indexed && ch.virtual));
  const planned = fields.map((f, i): MessageField => {
    const binding = bindingOf(f);
    const isIndex = f.key === index;
    const { dataType: stored, ...unTyped } = binding;
    const dataType =
      stored != null && stored !== "" && converts(f, stored) ? stored : undefined;
    const ch = live.get(reused[i]);
    // A deleted channel, or one on an index that another message writes, needs a new
    // channel too.
    const replaced = ch == null ? reused[i] !== 0 : stale(f, ch) || onTaken(ch);
    if (stale(f, live.get(storedKeys[i]))) delete held[storedKey(f)];
    const name = channel.escapeInvalidName(f.name);
    return {
      key: f.key,
      pointer: storedKey(f),
      name: `${prefixOf(name)}_${name}`,
      dataType: isIndex
        ? DataType.TIMESTAMP.toString()
        : bindingDataType({ dataType }, f),
      channel: replaced ? 0 : binding.channel,
      replaces: replaced && ch != null ? ch.key : 0,
      binding: dataType == null ? unTyped : { ...unTyped, dataType },
    };
  });
  const channels = Task.planReadChannels({
    planner,
    props: props == null ? undefined : { index: storedIndex, channels: held },
    fields: planned,
    namePrefix: prefixOf(Task.ARRIVAL_NAME),
    indexKey: index ?? "",
    indexed: () => indexed,
  });
  const time = message.payload.fields.some(({ key }) => key === read.time)
    ? read.time
    : undefined;
  return { time, fields: planned, channels };
};

/**
 * @returns the channel that each field of a message binds once deployed, by field key,
 * other than the ones that deploying creates.
 */
export const keptChannels = ({
  channels: plan,
}: MessagePlan): Record<string, channel.Key> =>
  plan.indexField != null && plan.newIndex == null
    ? { ...plan.channels, [plan.indexField]: plan.index }
    : plan.channels;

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
): MessagePlan[] =>
  bound.map((b) => {
    const plan = planMessage(planner, b, prefixOf(b), propsOf(b), written, bound);
    Object.values(keptChannels(plan)).forEach((ch) => written.add(ch));
    return plan;
  });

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
