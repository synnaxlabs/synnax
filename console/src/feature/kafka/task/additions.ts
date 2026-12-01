// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, icd, kafka } from "@synnaxlabs/client";
import { json, map, unique, uuid } from "@synnaxlabs/x";

import type { ReadRecord } from "@/feature/kafka/task/types";
import { ICD } from "@/platform/icd";

/** The pointers of the fields picked from each shape of a sample, by shape key. */
export type Picks = Map<string, Set<string>>;

/** The text of the Default input of each picked field, by shape key, then pointer. */
export type FieldDefaults = Map<string, Map<string, string>>;

/**
 * The Default input of each field that an add creates and that takes a default, by
 * shape key, then pointer. Each says why its text spells no default, or is undefined
 * when the text spells one or is empty.
 */
export type Inputs = Map<string, Map<string, string | undefined>>;

/** The new enumerations that the fields an add creates link, by key. */
export type Enumerations = Map<enumeration.Key, ICD.UnnamedEnumeration>;

/** @returns read, after it adds its new enumeration, if any, to enumerations. */
const collect = (read: ICD.ReadField, enumerations: Enumerations): ICD.ReadField => {
  if (read.enumeration != null)
    enumerations.set(read.enumeration.key, read.enumeration);
  return read;
};

/**
 * @returns field with the default that the Default input of f in shape spells, or
 * field as it is when the text spells none. Adds the input to inputs.
 */
const withInput = (
  { field, enumeration }: ICD.ReadField,
  f: json.InferredField,
  shape: json.Shape,
  defaults: FieldDefaults,
  inputs: Inputs,
): icd.JSONField => {
  const key = json.shapeKey(shape);
  const text = defaults.get(key)?.get(f.pointer) ?? "";
  const shown = map.getOrInsert(inputs, key, () => new Map());
  // One input can give its text to fields of both passes. The first problem stays.
  try {
    const parsed = ICD.parseDefault(field, text, enumeration?.entries);
    if (!shown.has(f.pointer)) shown.set(f.pointer, undefined);
    return parsed;
  } catch (e) {
    if (shown.get(f.pointer) == null)
      shown.set(f.pointer, e instanceof Error ? e.message : String(e));
    return field;
  }
};

/**
 * @returns whether f of shape takes a default: some records lack it, and it is not the
 * timestamp of shape.
 */
const takesDefault = (shape: json.Shape, f: json.InferredField): boolean =>
  f.optional && f.pointer !== shape.index;

/**
 * @returns a read field of f in shape named name. A field that some records lack takes
 * the default of its Default input.
 */
const createField = (
  f: json.InferredField,
  name: string,
  shape: json.Shape,
  defaults: FieldDefaults,
  inputs: Inputs,
  enumerations: Enumerations,
): icd.JSONField => {
  const read = collect(ICD.createReadField(f, name), enumerations);
  return takesDefault(shape, f)
    ? withInput(read, f, shape, defaults, inputs)
    : read.field;
};

/** A message that new records read, and those records. */
export interface Addition {
  /** The ICD that holds the message. Absent, the ICD that the most records read. */
  icd?: icd.Key;
  message: icd.Message;
  /** The key of the shape whose new records read the message. Absent for none. */
  shape?: string;
  /** Whether an ICD holds the message already. Absent, Add data puts it in one. */
  reused?: boolean;
  /** The fields that a held message gains. */
  appended?: icd.JSONField[];
  /** The Kafka keys of the new records that read the message. */
  recordKeys: string[];
  /** The key of the field that indexes the message. Absent when Kafka stamps it. */
  index?: icd.FieldKey;
  /** The keys of the fields of the message that the records read. */
  fields: icd.FieldKey[];
}

/** @returns the key of a record of topic in the read properties of a device. */
export const sourceKey = (topic: string, recordKey: string): string =>
  `${topic}#${recordKey}`;

/** @returns the messages of an ICD, by its key. */
export type MessagesOf = (icdKey: icd.Key) => icd.Message[];

/** What a record reads in one of its JSON messages. */
interface MessageRead {
  /** The position of the message in the reads of the record. */
  read: number;
  message: icd.MessageKey;
  name: string;
  match?: icd.JSONMatch;
  /** The fields that the record reads in the message, by pointer. */
  fields: Map<string, icd.JSONField>;
}

/** What the records of the task read, by Kafka key. */
export interface Reads {
  /** What the records of each key read, in each of their JSON messages. */
  messages: Map<string, MessageRead[]>;
  /** The keys with a record that reads no JSON message. */
  jsonless: Set<string>;
  /** The ICD of the record of each key. */
  icds: Map<string, icd.Key>;
}

/** @returns what a record reads in each of its JSON messages. */
const messageReads = (record: ReadRecord, held: icd.Message[]): MessageRead[] =>
  record.messages.flatMap(({ message, bindings }, read): MessageRead[] => {
    const found = held.find(({ key }) => key === message);
    if (found == null) return [];
    const { name, payload } = found;
    if (payload.format !== "json") return [];
    const bound = new Set(bindings.map(({ field }) => field));
    const fields = payload.fields.filter(({ key }) => bound.has(key));
    return [
      {
        read,
        message,
        name,
        match: payload.match,
        fields: new Map(fields.map((f) => [f.pointer, f])),
      },
    ];
  });

/** @returns the message of messages that the Core gives the documents of shape. */
const routeOf = (shape: json.Shape, messages: MessageRead[]) =>
  ICD.route(shape, messages, ({ fields }) => fields.keys());

/** @returns the messages that the records of a Kafka key read. */
const messagesOfKey = ({ messages }: Reads, key: string): MessageRead[] =>
  messages.get(key) ?? messages.get("") ?? [];

/**
 * @returns what the enabled records of each Kafka key read. The Core skips disabled
 * records.
 */
export const readsOf = (records: ReadRecord[], messagesOf: MessagesOf): Reads => {
  const reads: Reads = { messages: new Map(), jsonless: new Set(), icds: new Map() };
  for (const record of records) {
    if (record.disabled) continue;
    const own = messageReads(record, messagesOf(record.icd));
    if (own.length === 0) reads.jsonless.add(record.recordKey);
    reads.icds.set(record.recordKey, record.icd);
    map.getOrInsert(reads.messages, record.recordKey, () => []).push(...own);
  }
  return reads;
};

/**
 * @returns the fields of a shape that the record of the empty key reads for the keys of
 * the shape with no record of their own, by pointer. That is in the message that the
 * Core gives the documents of the shape. A new record of those keys reads them too, so
 * the keys keep their fields when they leave that record.
 */
export const carriedFields = (
  shape: json.Shape,
  { messages }: Reads,
): Map<string, icd.JSONField> => {
  const carried = new Map<string, icd.JSONField>();
  if (shape.sources.every((key) => messages.has(key))) return carried;
  const routed = routeOf(shape, messages.get("") ?? []).message?.fields;
  shape.fields.forEach(({ pointer }) => {
    const field = routed?.get(pointer);
    if (pointer !== shape.index && field != null) carried.set(pointer, field);
  });
  return carried;
};

/**
 * @returns why a pick cannot take the values of a shape: its documents go to more than
 * one message of a key, or they meet two rules of a key, which the Core refuses.
 */
export const blockOf = (
  shape: json.Shape,
  reads: Reads,
): ICD.Picker.Block | undefined =>
  shape.sources
    .map((key) => ICD.Picker.blockOf(routeOf(shape, messagesOfKey(reads, key))))
    .find((block) => block != null);

/** @returns whether a pick of a shape can extend each record of its keys. */
export const isExtendable = (shape: json.Shape, reads: Reads): boolean =>
  !shape.sources.some((key) => reads.jsonless.has(key)) &&
  blockOf(shape, reads) == null;

/**
 * @returns the ICDs whose records of the keys of shape read no message that the Core
 * gives the documents of shape. A pick of shape gives those records a message for its
 * kind.
 */
export const kindsOf = (shape: json.Shape, { messages, icds }: Reads): icd.Key[] =>
  unique.unique(
    shape.sources.flatMap((key) => {
      const own = messages.get(key);
      const icdKey = icds.get(key);
      return own == null || icdKey == null || routeOf(shape, own).message != null
        ? []
        : [icdKey];
    }),
  );

/** @returns whether a route gives documents no message, because they fit several. */
const isBlocked = ({ split, matches }: ICD.Route<MessageRead>): boolean =>
  split != null || matches != null;

/**
 * @returns whether the records of the keys of shape in icdKey can start to read message
 * for the kind of shape. The Core must then give message the documents of shape, and
 * give the documents of each other shape of those keys what it gives them now. A record
 * whose messages take shape starts no read. Another record that reads message cannot.
 * @param shapes - The shapes of the sample of shape.
 */
export const isKindReusable = (
  shape: json.Shape,
  message: icd.Message,
  icdKey: icd.Key,
  shapes: json.Shape[],
  { messages, icds }: Reads,
): boolean => {
  const { payload } = message;
  if (payload.format !== "json") return false;
  return shape.sources.every((key) => {
    const own = messages.get(key);
    if (own == null || icds.get(key) !== icdKey) return true;
    if (routeOf(shape, own).message != null) return true;
    if (own.some((r) => r.message === message.key)) return false;
    const after = [
      ...own,
      {
        read: own.length,
        message: message.key,
        name: message.name,
        match: payload.match,
        fields: new Map(payload.fields.map((f) => [f.pointer, f])),
      },
    ];
    return shapes
      .filter(({ sources }) => sources.includes(key))
      .every((other) => {
        const next = routeOf(other, after);
        if (other === shape)
          return !isBlocked(next) && next.message?.message === message.key;
        const now = routeOf(other, own);
        return (
          isBlocked(next) === isBlocked(now) &&
          next.message?.message === now.message?.message
        );
      });
  });
};

/**
 * @returns the pointers that every key of a shape reads in the message that the Core
 * gives the documents of the shape: its fields in the task. A key with no record of its
 * own reads what the record of the empty key reads.
 */
export const takenPointers = (shape: json.Shape, reads: Reads): Set<string> => {
  const [first, ...rest] = shape.sources.map(
    (key) => new Set(routeOf(shape, messagesOfKey(reads, key)).message?.fields.keys()),
  );
  return new Set([...(first ?? [])].filter((p) => rest.every((r) => r.has(p))));
};

/**
 * @returns the fields that a click on a shape picks: each one but its index that a key
 * of the shape does not read. A shape that is not extendable picks none.
 */
export const defaultPicks = (shape: json.Shape, reads: Reads): Set<string> => {
  if (!isExtendable(shape, reads)) return new Set();
  const taken = takenPointers(shape, reads);
  return new Set(
    shape.fields
      .filter(({ pointer }) => pointer !== shape.index && !taken.has(pointer))
      .map(({ pointer }) => pointer),
  );
};

/** @returns the Kafka keys of a shape with no record of their own. */
const freeKeys = (shape: json.Shape, { messages }: Reads): string[] =>
  shape.sources.filter((key) => !messages.has(key));

/** @returns the shapes with a key that has no record: the shapes of new records. */
export const freeShapes = (shapes: json.Shape[], reads: Reads): json.Shape[] =>
  shapes.filter((shape) => freeKeys(shape, reads).length > 0);

/**
 * @returns the group of each of free, the free shapes of a sample, by position. Shapes
 * that share a key with no record share a group, since one record reads the key. A
 * group is the position of its first shape.
 */
export const groupsOf = (free: json.Shape[], reads: Reads): number[] => {
  const parent = free.map((_, i) => i);
  const root = (i: number): number => (parent[i] === i ? i : root(parent[i]));
  const first = new Map<string, number>();
  free.forEach((shape, i) => {
    for (const key of freeKeys(shape, reads)) {
      const j = map.getOrInsert(first, key, () => i);
      const [a, b] = [root(i), root(j)].sort((x, y) => x - y);
      parent[b] = a;
    }
  });
  return free.map((_, i) => root(i));
};

/** @returns a match for the documents of shape, or nothing when it is the only kind. */
const matchOf = ({ present }: json.Shape): Pick<icd.JSONPayload, "match"> =>
  present == null ? {} : { match: { type: "present", pointer: present } };

const readOf = (
  message: icd.Message,
  index: icd.FieldKey | undefined,
  fields: icd.FieldKey[],
): icd.ReadMessage =>
  icd.readMessageZ.parse({
    message: message.key,
    index,
    bindings: fields.map((field) => ({ field })),
  });

/** The fields that messages gain in one add and the forms do not hold yet, by key. */
export type Appends = Map<icd.MessageKey, icd.JSONField[]>;

/**
 * @returns whether the new records of shape can read a message of fields. They cannot
 * when a field holds a field of the shape but cannot read its values, or holds the
 * timestamp of the shape in a field of another type.
 */
export const isReusable = (shape: json.Shape, fields: icd.JSONField[]): boolean => {
  const stamp = shape.fields.find(({ pointer }) => pointer === shape.index);
  return shape.fields.every((f) =>
    fields.every((h) => {
      if (!ICD.Reuse.covers(h, f.pointer)) return true;
      if (f === stamp && h.pointer === f.pointer && h.type !== "timestamp")
        return false;
      return ICD.Reuse.reads(h, f);
    }),
  );
};

/**
 * @returns the field of fields that holds the values of f, a field of a shape whose
 * timestamp is stamp. Only a timestamp field at its pointer holds stamp.
 */
const holderOf = (
  fields: icd.JSONField[],
  f: json.InferredField,
  stamp?: json.InferredField,
): icd.JSONField | undefined =>
  fields.find((h) =>
    f === stamp
      ? h.pointer === f.pointer && h.type === "timestamp"
      : ICD.Reuse.covers(h, f.pointer),
  );

/**
 * @returns an addition whose records read the message of fit for the free keys of
 * shape. The records read the picked and carried fields, indexed by the timestamp of
 * the shape. The message gains each of those fields that it lacks.
 * @param appends - What messages gain in this add. The fields that the message gains
 * join it.
 */
const reuse = (
  shape: json.Shape,
  { message }: ICD.Reuse.Fit,
  pointers: Set<string>,
  carried: Map<string, icd.JSONField>,
  recordKeys: string[],
  appends: Appends,
  defaults: FieldDefaults,
  inputs: Inputs,
  enumerations: Enumerations,
): Addition => {
  const gained = map.getOrInsert(appends, message.key, () => []);
  const stamp = shape.fields.find(({ pointer }) => pointer === shape.index);
  const holds = () => [...ICD.jsonFields(message), ...gained];
  const read = shape.fields.filter(
    (f) => f === stamp || pointers.has(f.pointer) || carried.has(f.pointer),
  );
  const lacking = read.filter((f) => holderOf(holds(), f, stamp) == null);
  const names = ICD.fieldNames(
    lacking.map(({ pointer }) => pointer),
    [...ICD.jsonFields(message), ...gained].map(({ name }) => name),
  );
  const appended = lacking.map((f, i) => {
    const field = carried.get(f.pointer);
    if (field != null) return { ...field, key: uuid.create() };
    const read = collect(ICD.createReadField(f, names[i]), enumerations);
    return f === stamp ? read.field : withInput(read, f, shape, defaults, inputs);
  });
  gained.push(...appended);
  const fields = holds();
  const index = stamp == null ? undefined : holderOf(fields, stamp, stamp)?.key;
  return {
    message,
    shape: json.shapeKey(shape),
    reused: true,
    appended,
    recordKeys,
    ...(index == null ? {} : { index }),
    fields: unique.unique(read.flatMap((f) => holderOf(fields, f, stamp)?.key ?? [])),
  };
};

/** @returns base, numbered from 2 until no message has the name. */
export const uniqueName = (base: string, taken: icd.Message[]): string => {
  const names = new Set(taken.map(({ name }) => name));
  if (!names.has(base)) return base;
  let n = 2;
  while (names.has(`${base} ${n}`)) n++;
  return `${base} ${n}`;
};

/** The ICD message that the records of a shape read, new records or those of a kind. */
export interface Target {
  icd: icd.Key;
  /** The message of icd that fits the shape. Absent, the shape gets a new message. */
  fit?: ICD.Reuse.Fit;
}

/**
 * @returns the messages that new records read for each shape with picks. Each record
 * reads a key of the shape with no record of its own. A shape reads the message of its
 * target. Else it gets a new message of the picked fields, the fields that its keys
 * carry, and its timestamp. A new message takes the name that nameOf gives its first
 * key. A shape that is one of several kinds adds the name of its present field, and its
 * message matches the documents that hold that field.
 * @param heldIn - The messages of an ICD, or of the ICD that the most records read for
 * undefined, as the forms hold them now. A new message takes none of their names.
 * @param targets - The target of each free shape, by position. A shape with none gets a
 * new message in the ICD that the most records read. A shape gets a new message instead
 * of its fit when the message gains a field in this add that cannot read it.
 * @param appends - What messages gain in this add. A held message gains the fields
 * that its new records read and it lacks.
 */
export const createAdditions = (
  shapes: json.Shape[],
  picks: Picks,
  defaults: FieldDefaults,
  inputs: Inputs,
  enumerations: Enumerations,
  reads: Reads,
  heldIn: (icdKey?: icd.Key) => icd.Message[],
  nameOf: (recordKey: string) => string,
  targets: (Target | undefined)[],
  appends: Appends,
): Addition[] => {
  const made = new Map<icd.Key | undefined, icd.Message[]>();
  return freeShapes(shapes, reads).flatMap((shape, i): Addition[] => {
    const pointers = picks.get(json.shapeKey(shape));
    const recordKeys = freeKeys(shape, reads);
    if (pointers == null || pointers.size === 0) return [];
    const carried = carriedFields(shape, reads);
    const target = targets.at(i);
    const held = heldIn(target?.icd);
    if (target?.fit != null) {
      const { fit } = target;
      const message = held.find(({ key }) => key === fit.message.key);
      if (message == null)
        throw new Error(`No held message has the key ${fit.message.key}`);
      const gained = appends.get(message.key) ?? [];
      if (isReusable(shape, [...ICD.jsonFields(message), ...gained]))
        return [
          {
            icd: target.icd,
            ...reuse(
              shape,
              { ...fit, message },
              pointers,
              carried,
              recordKeys,
              appends,
              defaults,
              inputs,
              enumerations,
            ),
          },
        ];
    }
    const picked = shape.fields.filter(
      ({ pointer }) =>
        pointer === shape.index || (pointers.has(pointer) && !carried.has(pointer)),
    );
    const names = ICD.fieldNames(
      picked.map(({ pointer }) => pointer),
      [...carried.values()].map(({ name }) => name),
    );
    const named = new Map(
      picked.map((f, i) => [
        f,
        createField(f, names[i], shape, defaults, inputs, enumerations),
      ]),
    );
    const fields = shape.fields.flatMap((f): icd.JSONField[] => {
      const field = carried.get(f.pointer);
      if (field != null) return [{ ...field, key: uuid.create() }];
      const own = named.get(f);
      return own == null ? [] : [own];
    });
    const index = fields.find(({ pointer }) => pointer === shape.index)?.key;
    const ofTarget = map.getOrInsert(made, target?.icd, () => []);
    const message: icd.Message = {
      key: uuid.create(),
      name: uniqueName(ICD.kindName(nameOf(recordKeys[0]), shape.present), [
        ...held,
        ...ofTarget,
      ]),
      payload: { format: "json", fields, ...matchOf(shape) },
    };
    ofTarget.push(message);
    return [
      {
        ...(target == null ? {} : { icd: target.icd }),
        message,
        shape: json.shapeKey(shape),
        recordKeys,
        ...(index == null ? {} : { index }),
        fields: fields.map(({ key }) => key),
      },
    ];
  });
};

/** The messages that the new record of a key reads, and their ICD. */
interface KeyReads {
  icd: icd.Key;
  messages: icd.ReadMessage[];
}

/**
 * @returns a record for each Kafka key of the additions, reading each message that adds
 * the key in the ICD of its additions.
 * @param home - The ICD of the additions that name none.
 * @throws if an addition has no ICD, or if two additions of a key name two ICDs.
 */
export const createRecords = (additions: Addition[], home?: icd.Key): ReadRecord[] => {
  const reads = new Map<string, KeyReads>();
  for (const { icd: named, message, recordKeys, index, fields } of additions) {
    const icdKey = named ?? home;
    if (icdKey == null) throw new Error(`No ICD holds the message ${message.name}`);
    const read = readOf(message, index, fields);
    for (const recordKey of recordKeys) {
      const rec = map.getOrInsert(reads, recordKey, (): KeyReads => ({
        icd: icdKey,
        messages: [],
      }));
      if (rec.icd !== icdKey)
        throw new Error(`The additions of the key ${recordKey} read two ICDs`);
      rec.messages.push(read);
    }
  }
  return [...reads].map(([recordKey, rec]) =>
    kafka.readRecordZ.parse({ ...rec, recordKey }),
  );
};

/**
 * Picks that a held message gains, because records of the task read it already, or
 * start to read it for a kind that they read no message of.
 */
export interface Extension {
  icd: icd.Key;
  message: icd.MessageKey;
  /** The fields that the message gains. */
  fields: icd.JSONField[];
  /** The field keys that each record starts to bind, by record and read index. */
  bindings: { record: string; read: number; fields: icd.FieldKey[] }[];
  /** The read of the message that each record starts, by record. */
  reads: { record: string; read: icd.ReadMessage }[];
}

/** An extension while it collects the picks of each shape. */
interface Draft extends Omit<Extension, "fields"> {
  /** Each field that the message gains, with the inferred fields that pick it. */
  added: {
    field: icd.JSONField;
    picks: { f: json.InferredField; shape: json.Shape }[];
  }[];
}

/** A message for a kind of document that records of the task read no message of. */
export interface KindMessage {
  icd: icd.Key;
  message: icd.Message;
  /** The read of the message that each record adds. */
  read: icd.ReadMessage;
  /** The keys of the records that start to read the message. */
  records: string[];
}

/**
 * Starts a read on record of the held message of fit, for the picked fields of shape
 * and its timestamp. The draft of the message gains each of those fields that it lacks.
 * @returns false, changing nothing, when the message as its draft leaves it no longer
 * fits shape, or when the record cannot read it for the kind of shape.
 * @param shapes - The shapes of the sample of shape.
 * @throws if held has no message of fit.
 */
const readHeld = (
  shape: json.Shape,
  picked: json.InferredField[],
  record: ReadRecord,
  { message: { key } }: ICD.Reuse.Fit,
  held: icd.Message[],
  drafts: Map<icd.MessageKey, Draft>,
  shapes: json.Shape[],
  reads: Reads,
): boolean => {
  const message = held.find((m) => m.key === key);
  if (message == null) throw new Error(`No held message has the key ${key}`);
  if (!isKindReusable(shape, message, record.icd, shapes, reads)) return false;
  const draft = drafts.get(key) ?? {
    icd: record.icd,
    message: key,
    added: [],
    bindings: [],
    reads: [],
  };
  const holds = () => [
    ...ICD.jsonFields(message),
    ...draft.added.map(({ field }) => field),
  ];
  if (!isReusable(shape, holds())) return false;
  drafts.set(key, draft);
  const stamp = shape.fields.find(({ pointer }) => pointer === shape.index);
  const read = shape.fields.filter((f) => f === stamp || picked.includes(f));
  const lacking = read.filter((f) => holderOf(holds(), f, stamp) == null);
  const names = ICD.fieldNames(
    lacking.map(({ pointer }) => pointer),
    holds().map(({ name }) => name),
  );
  draft.added.push(
    ...lacking.map((f, i) => ({
      field: ICD.createReadField(f, names[i]).field,
      picks: [{ f, shape }],
    })),
  );
  const fields = holds();
  const index = stamp == null ? undefined : holderOf(fields, stamp, stamp)?.key;
  const bound = read.flatMap((f) => holderOf(fields, f, stamp)?.key ?? []);
  draft.reads.push({
    record: record.key,
    read: readOf(message, index, unique.unique(bound)),
  });
  return true;
};

/**
 * @returns the picks that the enabled records of the task gain, in the message that the
 * Core gives the documents of each picked shape, and the keys of the shapes whose
 * records start to read a held message. A message gains each picked field that it does
 * not hold, once for all of its records. A record starts to read each picked field that
 * it does not read in that message. When no message of a record takes a shape, the
 * records of its ICD start to read the message of its target in that ICD, else a new
 * message for the kind.
 * @param targets - The targets of the kind of each shape, by shape key.
 * @throws if a picked shape is not extendable.
 */
export const createExtensions = (
  shapes: json.Shape[],
  picks: Picks,
  defaults: FieldDefaults,
  inputs: Inputs,
  enumerations: Enumerations,
  records: ReadRecord[],
  messagesOf: MessagesOf,
  nameOf: (recordKey: string) => string,
  targets: Map<string, Target[]>,
): { extensions: Extension[]; kinds: KindMessage[]; reused: Set<string> } => {
  const drafts = new Map<icd.MessageKey, Draft>();
  const kinds = new Map<string, KindMessage>();
  const reused = new Set<string>();
  const reads = readsOf(records, messagesOf);
  for (const shape of shapes) {
    const shapeKey = json.shapeKey(shape);
    const pointers = picks.get(shapeKey);
    if (pointers == null) continue;
    for (const record of records) {
      if (record.disabled || !shape.sources.includes(record.recordKey)) continue;
      const held = messagesOf(record.icd);
      const own = messageReads(record, held);
      if (own.length === 0)
        throw new Error(`Record ${record.key} reads no JSON message`);
      const { message: routed, split, matches } = routeOf(shape, own);
      if (split != null || matches != null)
        throw new Error(
          `Record ${record.key} has no one message for shape ${shapeKey}`,
        );
      const picked = shape.fields.filter(
        (f) => pointers.has(f.pointer) && routed?.fields.has(f.pointer) !== true,
      );
      if (picked.length === 0) continue;
      if (routed == null) {
        const fit = targets.get(shapeKey)?.find(({ icd: k }) => k === record.icd)?.fit;
        if (
          fit != null &&
          readHeld(shape, picked, record, fit, held, drafts, shapes, reads)
        ) {
          reused.add(shapeKey);
          continue;
        }
        const kind = map.getOrInsert(kinds, `${record.icd}\n${shapeKey}`, () => {
          const made = [...kinds.values()].filter(({ icd }) => icd === record.icd);
          const taken = [...held, ...made.map(({ message }) => message)];
          return createKindMessage(
            shape,
            picked,
            record,
            taken,
            nameOf,
            defaults,
            inputs,
            enumerations,
          );
        });
        kind.records.push(record.key);
        continue;
      }
      const { read } = routed;
      const { message } = record.messages[read];
      const draft = map.getOrInsert(drafts, message, () => ({
        icd: record.icd,
        message,
        added: [],
        bindings: [],
        reads: [],
      }));
      for (const a of draft.added)
        a.picks.push(
          ...picked
            .filter(({ pointer }) => pointer === a.field.pointer)
            .map((f) => ({ f, shape })),
        );
      const holds = [
        ...ICD.jsonFields(held.find(({ key }) => key === message)),
        ...draft.added.map(({ field }) => field),
      ];
      const missing = picked.filter((f) => !holds.some((h) => h.pointer === f.pointer));
      const names = ICD.fieldNames(
        missing.map(({ pointer }) => pointer),
        holds.map(({ name }) => name),
      );
      const added = missing.map((f, i) => ICD.createReadField(f, names[i]).field);
      draft.added.push(
        ...added.map((field, i) => ({ field, picks: [{ f: missing[i], shape }] })),
      );
      const existing = holds.filter((h) => picked.some((f) => f.pointer === h.pointer));
      draft.bindings.push({
        record: record.key,
        read,
        fields: [...existing, ...added].map(({ key }) => key),
      });
    }
  }
  const extensions = [...drafts.values()].map(({ added, ...rest }) => ({
    ...rest,
    // The first pick that takes a default gives the merged field its input.
    fields: added.map(({ field, picks }) => {
      const [merged] = ICD.mergeFields(picks.map(({ f }) => f));
      const read = collect(ICD.createReadField(merged, field.name), enumerations);
      const built = { ...read, field: { ...read.field, key: field.key } };
      const input = picks.find(({ f, shape }) => takesDefault(shape, f));
      return input == null
        ? built.field
        : withInput(built, input.f, input.shape, defaults, inputs);
    }),
  }));
  return { extensions, kinds: [...kinds.values()], reused };
};

/** @returns a message of the picked fields of shape and its timestamp, unread. */
const createKindMessage = (
  shape: json.Shape,
  picked: json.InferredField[],
  record: ReadRecord,
  taken: icd.Message[],
  nameOf: (recordKey: string) => string,
  defaults: FieldDefaults,
  inputs: Inputs,
  enumerations: Enumerations,
): KindMessage => {
  const kept = shape.fields.filter(
    (f) => f.pointer === shape.index || picked.includes(f),
  );
  const names = ICD.fieldNames(kept.map(({ pointer }) => pointer));
  const fields = kept.map((f, i) =>
    createField(f, names[i], shape, defaults, inputs, enumerations),
  );
  const message: icd.Message = {
    key: uuid.create(),
    name: uniqueName(ICD.kindName(nameOf(record.recordKey), shape.present), taken),
    payload: { format: "json", fields, ...matchOf(shape) },
  };
  const index = fields.find(({ pointer }) => pointer === shape.index)?.key;
  const read = readOf(
    message,
    index,
    fields.map(({ key }) => key),
  );
  return { icd: record.icd, message, read, records: [] };
};
