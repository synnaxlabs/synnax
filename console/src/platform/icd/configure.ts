// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type icd, type Synnax, ValidationError } from "@synnaxlabs/client";
import { DataType, map, primitive } from "@synnaxlabs/x";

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

/** A multiplexor and the sorted values of it that select a field. */
interface Selection {
  multiplexor: icd.FieldKey;
  values: number[];
}

/**
 * @returns what selects field, or undefined for a field that each payload holds. The
 * Core refuses two fields on one index when their selections differ.
 */
const selectionOf = (field?: Field): Selection | undefined => {
  if (field == null || !("multiplexor" in field)) return undefined;
  const { multiplexor, multiplexValues, default: fallback } = field;
  if (multiplexor == null || fallback != null) return undefined;
  return { multiplexor, values: [...multiplexValues].sort((a, b) => a - b) };
};

/** @returns a key that two fields share when they have the same selection. */
const selectionKey = (field?: Field): string => {
  const selection = selectionOf(field);
  return selection == null ? "" : JSON.stringify(selection);
};

/**
 * @returns sorted values as a name holds them, such as `1_4_to_7` for 1, 4, 5, 6, and
 * 7. A DBC file can select a field at thousands of values in sequence.
 */
const nameOfValues = (values: number[]): string => {
  const spans: { from: number; to: number }[] = [];
  for (const value of values) {
    const last = spans.at(-1);
    if (last != null && value <= last.to + 1) last.to = value;
    else spans.push({ from: value, to: value });
  }
  return spans
    .map(({ from, to }) => (from === to ? `${from}` : `${from}_to_${to}`))
    .join("_");
};

/** The fields that a message reads with one selection, which share an index. */
interface Group {
  selection: string;
  fields: Field[];
  /**
   * Names the selection in the name of a new index, such as `mode_1`. Empty when each
   * payload holds the fields, or when the message has one group.
   */
  label: string;
}

/**
 * @returns the fields that a message reads, grouped by selection. A message with no
 * fields has one empty group, and so does one with a time field: only a binary field
 * has a multiplexor, and only a JSON field gives the time.
 */
const groupsOf = ({ message, fields }: BoundMessage<ReadSource>): Group[] => {
  const groups = new Map<string, Field[]>();
  if (fields.length === 0) groups.set("", []);
  for (const f of fields) map.getOrInsert(groups, selectionKey(f), () => []).push(f);
  const labelOf = (field: Field): string => {
    const selection = selectionOf(field);
    if (selection == null || groups.size === 1) return "";
    const { multiplexor, values } = selection;
    const name = message.payload.fields.find(({ key }) => key === multiplexor)?.name;
    return channel.escapeInvalidName([name, nameOfValues(values)].join("_"));
  };
  return [...groups].map(([selection, held]) => ({
    selection,
    fields: held,
    label: labelOf(held[0]),
  }));
};

/** @returns the name, after its prefix, of a new index of arrival times. */
const arrivalName = (label: string): string =>
  label === "" ? Task.ARRIVAL_NAME : `${label}_${Task.ARRIVAL_NAME}`;

/**
 * @returns the name of the channel of each field that a message reads, after its
 * prefix, and the names of new indexes of arrival times when it reads no time field.
 */
const channelNames = (bound: BoundMessage<ReadSource>): string[] => {
  const { source, read, fields } = bound;
  const names = fields.map(({ name }) => channel.escapeInvalidName(name));
  const timed = fields.some(({ key }) => key === source.messages[read].time);
  if (timed) return names;
  return [...names, ...groupsOf(bound).map(({ label }) => arrivalName(label))];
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
  /** The channels of the fields, without those that others holds. */
  channels: Task.ReadChannelPlan;
  /**
   * The channels of each other group of fields, when different multiplexor values
   * select the fields. Each group has an index of its own.
   */
  others?: Task.ReadChannelPlan[];
}

/** @returns the index of ch: its own key for an index, or 0 for a virtual channel. */
const indexOf = (ch: channel.Channel): channel.Key => (ch.isIndex ? ch.key : ch.index);

/**
 * Plans the channel of each field of a group: the one it has, the one stored for the
 * field, or a new one of the binding's data type. A channel that is gone or no longer
 * suits its field is replaced, and leaves the stored channels. Changes neither the
 * message nor props.
 *
 * @param planner - Reads for every source that the task plans, and names their new
 * channels.
 * @param prefixOf - Returns the prefix of a channel that it creates, from its name.
 * @param props - What the device stores for the group.
 * @param elsewhere - The channels that other messages write, and those that earlier
 * groups of the message keep, with their indexes. The index of each one and every
 * channel on it are replaced. A channel that props store on an index that the
 * message's own bindings write is lent: the group keeps the index, and its field takes
 * the channel back.
 */
const planGroup = (
  planner: Task.Planner,
  { source, read: r, message }: BoundMessage<ReadSource>,
  { fields, label }: Group,
  prefixOf: (name: string) => string,
  props: Task.ReadChannelProps | undefined,
  elsewhere: ReadonlySet<channel.Key>,
): MessagePlan => {
  const read = source.messages[r];
  const held = { ...props?.channels };
  const bindingOf = (f: Field): icd.ReadBinding =>
    read.bindings.find(({ field }) => field === f.key) ?? { field: f.key, channel: 0 };
  const own = new Set(
    read.bindings.map(({ channel }) => channel).filter((key) => !elsewhere.has(key)),
  );
  const retrieve = (keys: channel.Key[]): channel.Channel[] =>
    keys.map((key) => planner.retrieve(key)).filter((ch) => ch != null);
  const bound = elsewhere.size === 0 ? [] : retrieve([...elsewhere, ...own]);
  const live = new Map(
    retrieve([...own, ...Object.values(held)]).map((ch) => [ch.key, ch]),
  );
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
    const written = own.has(key) || elsewhere.has(key);
    if (bindingOf(f).channel === 0 && written && !lentKeys.has(key))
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
  // The message keeps the index of its stored channels, read before the plan drops a
  // stale one.
  const heldIndex = Object.values(props?.channels ?? {})
    .map((key) => live.get(key))
    .map((ch) => (ch == null ? 0 : indexOf(ch)))
    .find(primitive.isNonZero);
  const storedIndex = heldIndex == null || taken.has(heldIndex) ? undefined : heldIndex;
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
  const indexPrefix = prefixOf(arrivalName(label));
  const channels = Task.planReadChannels({
    planner,
    props: props == null ? undefined : { channels: held },
    index: storedIndex,
    fields: planned,
    namePrefix: label === "" ? indexPrefix : `${indexPrefix}_${label}`,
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
  channels,
  others = [],
}: MessagePlan): Record<string, channel.Key> =>
  Object.assign(
    {},
    ...[channels, ...others].map((plan) =>
      plan.indexField != null && plan.newIndex == null
        ? { ...plan.channels, [plan.indexField]: plan.index }
        : plan.channels,
    ),
  );

/**
 * @returns the name of the channel that deploying creates for the field with key, or
 * undefined when the field keeps a channel.
 */
export const newChannelName = (
  { channels, others = [] }: MessagePlan,
  key: string,
): string | undefined =>
  [channels, ...others]
    .map((plan) => Task.newChannelName(plan, key))
    .find((name) => name != null);

/**
 * Plans the channels of a message, with an index for each group of its fields that the
 * same payloads hold. Changes neither bound nor props.
 *
 * @param prefix - The prefix of the names of the channels it creates.
 * @param props - What the device stores for the message.
 * @param written - The channels that bindings write.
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
  reads: readonly BoundMessage<ReadSource>[],
): MessagePlan => {
  const { source, read, message, fields } = bound;
  const clashes = new Set(
    reads.filter((b) => b.source === source && b.read !== read).flatMap(channelNames),
  );
  const kind = kindOfMessage(message);
  const kindPrefix =
    kind == null ? prefix : `${prefix}_${channel.escapeInvalidName(kind)}`;
  const prefixOf = (name: string): string => (clashes.has(name) ? kindPrefix : prefix);
  const { bindings } = source.messages[read];
  const channelOf = (f: Field): channel.Key => {
    const own = bindings.find(({ field }) => field === f.key)?.channel ?? 0;
    return own === 0 ? (props?.channels[storedKey(f)] ?? 0) : own;
  };
  // When groups have channels on one index, the first group keeps it, and the fields of
  // the others move to new channels. The name of an index tells which group it was made
  // for, so a group on an index of its own name goes first. Then one on a single index
  // does, because one on several can keep another, and then the one with more channels.
  const ranked = groupsOf(bound)
    .map((group) => {
      const name = arrivalName(group.label);
      const ownName = `${prefixOf(name)}_${name}`;
      const held = group.fields
        .map((f) => planner.retrieve(channelOf(f)))
        .filter((ch) => ch != null)
        .map(indexOf)
        .filter(primitive.isNonZero);
      const indexes = [...new Set(held)];
      return {
        group,
        named: indexes.some((key) => planner.retrieve(key)?.name === ownName),
        single: indexes.length === 1,
        live: held.length,
      };
    })
    .sort(
      (a, b) =>
        Number(b.named) - Number(a.named) ||
        Number(b.single) - Number(a.single) ||
        b.live - a.live,
    );
  const byKey = new Map(message.payload.fields.map((f) => [storedKey(f), f]));
  const stored = new Map<string, Record<string, channel.Key>>();
  for (const [at, key] of Object.entries(props?.channels ?? {}))
    map.getOrInsert(stored, selectionKey(byKey.get(at)), () => ({}))[at] = key;
  const elsewhere = new Set(written);
  for (const b of bindings) elsewhere.delete(b.channel);
  const plans = ranked.map(({ group }) => {
    const channels = stored.get(group.selection) ?? {};
    stored.delete(group.selection);
    const plan = planGroup(
      planner,
      bound,
      group,
      prefixOf,
      props == null ? undefined : { channels },
      elsewhere,
    );
    for (const key of [plan.channels.index, ...Object.values(keptChannels(plan))])
      if (primitive.isNonZero(key)) elsewhere.add(key);
    return plan;
  });
  const planned = new Map(plans.flatMap((p) => p.fields).map((f) => [f.key, f]));
  const [{ time, channels }, ...others] = plans;
  // Deploying the first group stores what every group keeps, and the others add to it.
  const saved: Record<string, channel.Key> = Object.assign(
    {},
    ...stored.values(),
    ...plans.map((p) => p.channels.props?.channels),
  );
  return {
    time,
    fields: fields.map(({ key }) => planned.get(key)).filter((f) => f != null),
    channels: { ...channels, props: channels.props && { channels: saved } },
    others: others.length === 0 ? undefined : others.map((p) => p.channels),
  };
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
  { time, fields, channels, others = [] }: MessagePlan,
  stored?: Task.StoredChannels,
): Promise<void> => {
  let failed = true;
  try {
    await Task.applyReadChannels(client, channels, fields, stored);
    // Each group stores its channels beside those that the groups before it stored.
    for (const plan of others) {
      const props = stored?.read[stored.key] ?? null;
      await Task.applyReadChannels(client, { ...plan, props }, fields, stored);
    }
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
