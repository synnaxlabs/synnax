// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, icd, Synnax } from "@synnaxlabs/client";
import { ICD as PICD } from "@synnaxlabs/pluto";
import { array, DataType, type deep, map, unique } from "@synnaxlabs/x";

import { converts } from "@/platform/icd/dataType";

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

/** A field of a message of any format. */
export type Field = icd.JSONField | icd.TextField | icd.BinaryField;

/** @returns the path of the fields of a message in the form of its ICD. */
export const fieldsPath = (key: icd.MessageKey): deep.Path<Field[]> =>
  PICD.formPath.messages[key].payload.fields;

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
 * @returns the fields that a read gives channels: the bound ones. A time field with no
 * binding gets no channel.
 */
export const readFields = <F extends Field>(
  fields: F[],
  { bindings }: Pick<icd.ReadMessage, "bindings">,
): F[] => fields.filter(({ key }) => bindings.some(({ field }) => field === key));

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

/** @returns the data types that a channel of field cannot take. */
export const hiddenDataTypes = (field: Field): DataType[] =>
  DataType.ALL.filter((dt) => !converts(field, dt.toString()));

/**
 * @returns read, timed by the field of next, or on arrival when next is undefined. The
 * new time field keeps its own channel, and reads into indexChannel when it has none.
 * The old time field keeps a data channel, and loses a binding to indexChannel or to
 * no channel.
 *
 * @param indexChannel - The index channel that the old time field writes, or 0.
 */
export const withTime = (
  read: icd.ReadMessage,
  next: icd.FieldKey | undefined,
  indexChannel: channel.Key,
): icd.ReadMessage => {
  const own = read.bindings.find(
    ({ field, channel }) => field === next && channel !== 0,
  );
  const bindings = read.bindings.filter(
    ({ field, channel }) =>
      field !== next &&
      (field !== read.time || (channel !== 0 && channel !== indexChannel)),
  );
  if (next == null) return { message: read.message, bindings };
  const binding = own ?? { field: next, channel: indexChannel };
  return { message: read.message, time: next, bindings: [...bindings, binding] };
};
