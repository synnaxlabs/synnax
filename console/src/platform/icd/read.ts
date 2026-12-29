// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd, scale, Synnax } from "@synnaxlabs/client";
import { ICD } from "@synnaxlabs/pluto";
import { array, DataType, type deep, map, type record, unique } from "@synnaxlabs/x";

import { converts } from "@/platform/icd/dataType";
import { Task } from "@/platform/task";

/** A source of a read task, such as a topic or a record, that reads ICD messages. */
export interface ReadSource {
  icd: icd.Key;
  disabled: boolean;
  messages: icd.ReadMessage[];
}

/**
 * @returns the ICD that takes the messages of new sources: the one that the most
 * sources read, or the first of those. Undefined when no source reads one.
 */
export const mostRead = (sources: Pick<ReadSource, "icd">[]): icd.Key | undefined => {
  const counts = new Map<icd.Key, number>();
  for (const { icd: key } of sources) map.increment(counts, key);
  return array.maxBy([...counts], ([, n]) => n)?.[0];
};

/** The messages of each ICD, by ICD key. */
export type Messages = Map<icd.Key, icd.Message[]>;

/** @returns a message that the source reads, from the source's own ICD. */
export const messageOf = (
  messages: Messages,
  source: ReadSource,
  read: number,
): icd.Message | undefined =>
  messages
    .get(source.icd)
    ?.find(({ key }) => key === source.messages.at(read)?.message);

/** A field of a message of any format. */
export type Field = icd.JSONField | icd.TextField | icd.BinaryField;

/** @returns the path of the fields of a message in the form of its ICD. */
export const fieldsPath = (key: icd.MessageKey): deep.Path<Field[]> =>
  ICD.formPath.messages[key].payload.fields;

export const jsonFields = (message?: icd.Message | null): icd.JSONField[] =>
  message?.payload.format === "json" ? message.payload.fields : [];

/** @returns message with fields after its own fields. */
export const withFields = (
  message: icd.Message,
  fields: icd.JSONField[],
): icd.Message => {
  const { payload } = message;
  if (payload.format !== "json")
    throw new Error(`Message ${message.key} is not a JSON message`);
  return {
    ...message,
    payload: { ...payload, fields: [...payload.fields, ...fields] },
  };
};

/**
 * @returns the fields of message that a write binds. The identifier field of a binary
 * message takes no binding.
 */
export const writeFields = (message?: icd.Message | null): Field[] => {
  if (message == null) return [];
  const { payload } = message;
  if (payload.format !== "binary" || payload.identifier?.type !== "field")
    return payload.fields;
  const { field } = payload.identifier;
  return payload.fields.filter(({ key }) => key !== field);
};

export const retrieveMessages = async (
  client: Synnax,
  keys: icd.Key[],
): Promise<Messages> => {
  const icds = await client.icds.retrieve(unique.unique(keys));
  return new Map(icds.map(({ key, messages }) => [key, messages]));
};

/**
 * @returns the key where a device stores the channel of field. A text or binary field
 * has no pointer, so it stores at its key, which no pointer can equal.
 */
export const storedKey = (field: Field): string =>
  "pointer" in field ? field.pointer : field.key;

/**
 * @returns the fields that a read gives channels: the bound ones. A time field times
 * the message, so it gets no channel, unless it has one or no other field is bound.
 */
export const readFields = <F extends Field>(
  fields: F[],
  { bindings, time }: Pick<icd.ReadMessage, "bindings" | "time">,
): F[] => {
  const bound = fields.filter(({ key }) => bindings.some(({ field }) => field === key));
  const hasChannel = bindings.some((b) => b.field === time && b.channel !== 0);
  return hasChannel ? bound : fieldsToBind(bound, time);
};

/**
 * @returns the fields that a new read of a message binds: each of fields but the time
 * field, which times the message and needs no channel. A read must bind a field, so it
 * binds a time field that comes alone.
 */
export const fieldsToBind = <F extends { key: icd.FieldKey }>(
  fields: F[],
  time?: icd.FieldKey,
): F[] => {
  const data = fields.filter(({ key }) => key !== time);
  return data.length === 0 ? fields : data;
};

/**
 * What a read tree shows of a field. It holds only JSON values, so a tree can compare
 * its structure as a string, and an edit to the rest of the field keeps the structure.
 */
export interface TreeField extends Pick<icd.BaseField, "key" | "name"> {
  readable: boolean;
}

/** @returns whether the Core can read the field: a JSON bytes field needs a pointer. */
export const isReadable = (field: Field): boolean =>
  !("type" in field) || field.type !== "bytes" || field.pointer !== "";

export const treeFieldOf = (field: Field): TreeField => ({
  key: field.key,
  name: field.name,
  readable: isReadable(field),
});

/**
 * @returns whether a read fills a missing value of field from its default. A now or
 * random default is the value of a send, so a read ignores it.
 */
export const fillsOnRead = (field: icd.JSONField): boolean => {
  if (field.default == null) return false;
  if (field.type === "timestamp" || field.type === "uuid")
    return field.default.type === "constant";
  return true;
};

/**
 * @returns whether a read can take the time of a message from the field: a JSON
 * timestamp with no default that a read fills.
 */
export const givesTime = (field?: Field): boolean =>
  field != null && "type" in field && field.type === "timestamp" && !fillsOnRead(field);

/** @returns the data types that a channel of field, read through a scale, refuses. */
export const hiddenDataTypes = (field: Field, through?: scale.Key): DataType[] =>
  DataType.ALL.filter((dt) => !converts(field, dt.toString(), through));

/** @returns each binding of the enabled sources, as an input of the task. */
export const readInputs = (sources: (ReadSource & record.Keyed)[]): Task.ReadInput[] =>
  sources
    .filter(({ disabled }) => !disabled)
    .flatMap(({ key, messages }) =>
      messages.flatMap(({ message, bindings }) =>
        bindings.map((binding) => ({
          key: `${key}/${message}/${binding.field}`,
          binding,
        })),
      ),
    );

/** @returns the scale of each binding of sources that has one. */
export const scalesOf = (sources: Pick<ReadSource, "messages">[]): scale.Key[] =>
  sources.flatMap(({ messages }) =>
    messages.flatMap(({ bindings }) =>
      bindings.flatMap((b) => (b.scale == null ? [] : [b.scale])),
    ),
  );

/**
 * @returns read with the field switched on or off. A field that is off keeps its
 * binding, so it has the same channel when it is on again.
 * @param create - Makes the binding of a field that read never bound.
 */
export const withRead = (
  read: icd.ReadMessage,
  field: icd.FieldKey,
  on: boolean,
  create: () => icd.ReadBinding,
): icd.ReadMessage => {
  const { bindings, disabledBindings } = read;
  const isField = (b: icd.ReadBinding): boolean => b.field === field;
  if (bindings.some(isField) === on) return read;
  const from = on ? disabledBindings : bindings;
  const to = on ? bindings : disabledBindings;
  const rest = from.filter((b) => !isField(b));
  const moved = [...to.filter((b) => !isField(b)), from.find(isField) ?? create()];
  return on
    ? { ...read, bindings: moved, disabledBindings: rest }
    : { ...read, bindings: rest, disabledBindings: moved };
};

/** @returns read with nothing of the field, for a field that leaves its message. */
export const withoutField = (
  { message, time, bindings, disabledBindings }: icd.ReadMessage,
  field: icd.FieldKey,
): icd.ReadMessage => ({
  message,
  ...(time !== field && { time }),
  bindings: bindings.filter((b) => b.field !== field),
  disabledBindings: disabledBindings.filter((b) => b.field !== field),
});

/** @returns read with each field that it reads or switched off on a new channel. */
export const unbindMessage = (read: icd.ReadMessage): icd.ReadMessage => ({
  ...read,
  bindings: read.bindings.map(Task.unbindRead),
  disabledBindings: read.disabledBindings.map(Task.unbindRead),
});

/**
 * @returns read, timed by the field of next, or on arrival when next is undefined. The
 * new time field and the old one each keep their channel and lose a binding to no
 * channel. The new one keeps a binding when the read would bind nothing without it.
 */
export const withTime = (
  read: icd.ReadMessage,
  next: icd.FieldKey | undefined,
): icd.ReadMessage => {
  const bindings = read.bindings.filter(
    ({ field, channel }) => channel !== 0 || (field !== next && field !== read.time),
  );
  const { message, disabledBindings } = read;
  if (next == null) return { message, bindings, disabledBindings };
  const timed = { message, time: next, bindings, disabledBindings };
  if (bindings.length > 0) return timed;
  return withRead(timed, next, true, () => ({ field: next, channel: 0 }));
};
