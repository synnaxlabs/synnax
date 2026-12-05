// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DisconnectedError, icd, type Synnax } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { ICD as PICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { DataType, deep } from "@synnaxlabs/x";

import { bindingDataType, encodes } from "@/platform/icd/dataType";
import { ZERO_DEFAULTS } from "@/platform/icd/default";
import {
  appendFields,
  editable,
  type EditParams,
  type Formats,
  type Inserter,
  useFormats,
  useMessages,
} from "@/platform/icd/Formats";
import { createMessage } from "@/platform/icd/inferred";
import {
  type Field,
  jsonFields,
  retrieveMessages,
  writeFields,
} from "@/platform/icd/read";
import { Reuse } from "@/platform/icd/reuse";
import { addHomeMessages, type AddHomeMessagesResult } from "@/platform/icd/sources";
import { Task } from "@/platform/task";

const channelBinding = (field: icd.FieldKey): icd.ChannelWriteBinding => ({
  type: "channel",
  field,
  channel: 0,
});

/** @returns the name that deploying gives the command channel of field after prefix. */
export const commandName = (prefix: string, { name }: Pick<Field, "name">): string =>
  `${prefix}_${channel.escapeInvalidName(name)}_cmd`;

/** Tells the user what to do when the ICD no longer has the message of a write. */
export const MISSING_DESCRIPTION =
  "The ICD no longer has this message. Pick another message format.";

/**
 * @returns message with no command channels, so deploying gives each field the channel
 * that the device stores for its address, or a new one.
 */
export const unbind = (message: icd.WriteMessage): icd.WriteMessage => ({
  ...message,
  bindings: message.bindings.map((b) =>
    b.type === "channel" ? { ...b, channel: 0 } : b,
  ),
});

/**
 * @returns the keys of the fields of payload that a fixed multiplexor never selects. A
 * multiplexor is fixed when no channel fills it, so it sends the identifier value, a
 * fixed value, or its default.
 */
export const unselected = (
  { fields, identifier }: icd.BinaryPayload,
  bindings: icd.WriteBinding[],
): Set<icd.FieldKey> => {
  const byKey = new Map(fields.map((f) => [f.key, f]));
  const fixedOf = ({ key, default: fallback }: icd.BinaryField): number | undefined => {
    if (identifier?.type === "field" && identifier.field === key)
      return Number(identifier.value.value);
    const b = bindings.find(({ field }) => field === key);
    if (b?.type === "channel") return undefined;
    const value = b == null ? fallback : b.value.value;
    return value == null ? undefined : Number(value);
  };
  const never = (field: icd.BinaryField): boolean => {
    // A chain longer than the fields is a cycle, which the Core refuses.
    for (let f = field, depth = 0; depth < fields.length; depth++) {
      const mux = f.multiplexor == null ? undefined : byKey.get(f.multiplexor);
      if (mux == null) return false;
      const value = fixedOf(mux);
      if (value != null && !f.multiplexValues.includes(value)) return true;
      f = mux;
    }
    return false;
  };
  return new Set(fields.filter(never).map(({ key }) => key));
};

/** @returns the fields of message that a fixed multiplexor never selects, by key. */
const unsentOf = (
  message: icd.Message,
  bindings: icd.WriteBinding[],
): Set<icd.FieldKey> =>
  message.payload.format === "binary"
    ? unselected(message.payload, bindings)
    : new Set<icd.FieldKey>();

/**
 * @returns bindings with no channel on a field in never, and a new channel on each
 * other field of fields that has no default and no binding.
 */
const complete = (
  bindings: icd.WriteBinding[],
  fields: Field[],
  never: Set<icd.FieldKey>,
): icd.WriteBinding[] => {
  const bound = new Set(bindings.map(({ field }) => field));
  return [
    ...bindings.filter((b) => b.type !== "channel" || !never.has(b.field)),
    ...fields
      .filter((f) => !never.has(f.key) && f.default == null && !bound.has(f.key))
      .map((f) => channelBinding(f.key)),
  ];
};

/**
 * @returns bindings, changed to suit the fields that the multiplexors of message
 * select: no channel on a field that a fixed multiplexor never selects, and a new
 * channel on each selected field with no default and no binding. An edit of a
 * multiplexor applies it, so the edit leaves a write that the Core accepts.
 */
export const select = (
  message: icd.Message,
  bindings: icd.WriteBinding[],
): icd.WriteBinding[] =>
  complete(bindings, writeFields(message), unsentOf(message, bindings));

/**
 * @returns whether bindings put a field that message has and sends on a channel. The
 * Core refuses a message that binds no channels, and a channel on a field that it never
 * sends. A save drops the binding of a field that message lacks.
 */
export const channeled = (
  message: icd.Message,
  bindings: icd.WriteBinding[],
): boolean => {
  const keys = new Set(writeFields(message).map(({ key }) => key));
  const never = unsentOf(message, bindings);
  return bindings.some(
    ({ type, field }) => type === "channel" && keys.has(field) && !never.has(field),
  );
};

/**
 * @returns the field of message that takes a channel when no field that it sends with
 * bindings has one: the first field that it sends and that selects no other field,
 * else the first field that it sends. A multiplexor on a channel can select each of
 * its fields, so each would need a channel or a default.
 */
export const channelField = (
  message: icd.Message,
  bindings: icd.WriteBinding[],
): Field | undefined => {
  const never = unsentOf(message, bindings);
  const sent = writeFields(message).filter(({ key }) => !never.has(key));
  const multiplexors = new Set(
    message.payload.format === "binary"
      ? message.payload.fields.map(({ multiplexor }) => multiplexor)
      : [],
  );
  return sent.find(({ key }) => !multiplexors.has(key)) ?? sent[0];
};

/**
 * @returns bindings, without the binding of a field that message lacks. A field that a
 * fixed multiplexor never selects takes no channel. Each other field with no default
 * and no binding takes a channel. When no field takes one, the field of channelField
 * does, because the Core refuses a message that binds no channels.
 */
const suit = (
  bindings: icd.WriteBinding[],
  message: icd.Message,
): icd.WriteBinding[] => {
  const fields = writeFields(message);
  const keys = new Set(fields.map(({ key }) => key));
  const kept = bindings.filter(({ field }) => keys.has(field));
  const suited = complete(kept, fields, unsentOf(message, kept));
  const first = channelField(message, kept);
  if (first == null || suited.some(({ type }) => type === "channel")) return suited;
  return [channelBinding(first.key), ...suited.filter((b) => b.field !== first.key)];
};

type ValueMatch = Exclude<icd.JSONMatch, { type: "present" }>;

const NUMBER_TYPES: readonly string[] = ["float", "integer", "unsigned"];

/** @returns rule's value as a value of field, or undefined if field cannot hold it. */
const ruleValue = (
  rule: ValueMatch,
  field: icd.JSONField,
): icd.WriteValue | undefined => {
  const numeric = NUMBER_TYPES.includes(rule.type) && NUMBER_TYPES.includes(field.type);
  if (!numeric && rule.type !== field.type) return undefined;
  let value: unknown = rule.value;
  if (numeric) value = field.type === "float" ? Number(rule.value) : String(rule.value);
  const parsed = icd.writeValueZ.safeParse({ type: field.type, value });
  return parsed.success ? parsed.data : undefined;
};

/**
 * @returns the write of message, with the bindings that a new pick starts with. The
 * field that a value match rule reads sends the value of the rule, so each write meets
 * the rule, or takes a channel when its type cannot hold the value.
 * @param bound - The keys of the fields that take a channel even with a default.
 */
export const create = (
  message: icd.Message,
  bound: icd.FieldKey[] = [],
): icd.WriteMessage => {
  const fields = jsonFields(message);
  const match = message.payload.format === "json" ? message.payload.match : undefined;
  const rule = match?.type === "present" ? undefined : match;
  const ruled =
    rule == null ? undefined : fields.find(({ pointer }) => pointer === rule.pointer);
  const fixed: icd.WriteBinding[] = [];
  if (rule != null && ruled != null) {
    const value = ruleValue(rule, ruled);
    fixed.push(
      value == null
        ? channelBinding(ruled.key)
        : { type: "value", field: ruled.key, value },
    );
  }
  const channels = bound.filter((key) => key !== ruled?.key).map(channelBinding);
  return { message: message.key, bindings: suit([...fixed, ...channels], message) };
};

/**
 * Appends each of fields at a pointer that no field of message covers, with the zero of
 * its type as its default when it has none, so each other write of the message still
 * sends it.
 * @returns the fields it appends.
 */
export const append = (
  to: Inserter,
  message: icd.Message,
  fields: icd.JSONField[],
): icd.JSONField[] => {
  const held = jsonFields(message);
  const lacked = fields
    .filter(({ pointer }) => !held.some((f) => Reuse.covers(f, pointer)))
    .map((field) =>
      field.default == null
        ? icd.jsonFieldZ.parse({ ...field, default: ZERO_DEFAULTS[field.type] })
        : field,
    );
  return appendFields(to, message, lacked);
};

export interface AddMessagesParams {
  client: Synnax;
  /** The open forms of the ICDs that the targets send messages of. */
  formats: Formats;
  /** The targets of the task that send ICD messages. */
  targets: { icd: icd.Key }[];
  /** The name of a new ICD. */
  name: string;
  /** The name and fields of each message to add. */
  messages: { name: string; fields: icd.JSONField[] }[];
}

const takesWriteTime = (field: icd.JSONField): field is icd.TimestampJSONField =>
  field.type === "timestamp" && field.default == null;

/** @returns field, sending the write time when it is a timestamp with no default. */
const sendWriteTime = (field: icd.JSONField): icd.JSONField =>
  takesWriteTime(field) ? { ...field, default: ZERO_DEFAULTS.timestamp } : field;

/**
 * @returns whether send gives field of the ICD the "now" default: it is a timestamp
 * with no default, and the user can edit the ICD.
 */
export const sendsWriteTime = (field: icd.JSONField, params: EditParams): boolean =>
  takesWriteTime(field) && editable(params);

export interface SendParams extends EditParams {
  client: Synnax;
  message: icd.Message;
  /** The keys of the fields that take a channel even with a default. */
  bound?: icd.FieldKey[];
}

/**
 * @returns the write of message for a new target, as create gives it. Each timestamp
 * field with no default that the write leaves unbound gains the "now" default in the
 * ICD, through its open form or else on the Core, so it sends the time of each write. A
 * target that binds the field keeps its channel. When the user cannot edit the ICD, the
 * field takes a channel instead.
 */
export const send = async ({
  client,
  formats,
  icd: key,
  message,
  bound = [],
}: SendParams): Promise<icd.WriteMessage> => {
  if (message.payload.format !== "json" || !editable({ client, formats, icd: key }))
    return create(message, bound);
  const { fields } = message.payload;
  const write = create(
    { ...message, payload: { ...message.payload, fields: fields.map(sendWriteTime) } },
    bound,
  );
  const { payload } = PICD.formPath.messages[message.key];
  const held = deep.variant(payload, "format", "json").fields;
  const paths = fields
    .filter((f) => takesWriteTime(f) && !write.bindings.some((b) => b.field === f.key))
    .map(({ key: field }) => deep.variant(held[field], "type", "timestamp").default);
  if (paths.length === 0) return write;
  const value = ZERO_DEFAULTS.timestamp;
  const form = formats.get(key);
  if (form != null) form.batch(() => paths.forEach((path) => form.set(path, value)));
  else
    await client.icds.dispatch(
      key,
      paths.map((path) => icd.set({ path: String(path).split("."), value })),
    );
  return write;
};

/**
 * @returns a function that sends the message of a format pick, as send does, then
 * calls onSent with its write. A failure shows an error status.
 */
export const usePick = (): ((
  key: icd.Key,
  message: icd.Message,
  onSent: (write: icd.WriteMessage) => void,
) => void) => {
  const client = PSynnax.use();
  const formats = useFormats();
  const handleError = Status.useErrorHandler();
  return (key, message, onSent) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      onSent(await send({ client, formats, icd: key, message }));
    }, "Failed to pick message format");
};

const createMessages = (
  messages: AddMessagesParams["messages"],
  taken: icd.Message[],
): icd.Message[] => {
  const created: icd.Message[] = [];
  for (const { name, fields } of messages)
    created.push(
      createMessage(name, fields.map(sendWriteTime), [...taken, ...created]),
    );
  return created;
};

/**
 * Adds a JSON message for each of messages to the ICD of the most targets, through its
 * form, or to a new ICD named name when no target sends one. A message name that the
 * ICD holds gets a number. A timestamp field with no default sends the time of each
 * write, so it takes no channel.
 */
export const addMessages = async ({
  client,
  formats,
  targets,
  name,
  messages,
}: AddMessagesParams): Promise<AddHomeMessagesResult> =>
  await addHomeMessages({
    client,
    formats,
    sources: targets,
    name,
    create: (held) => createMessages(messages, held),
  });

/** Keys and names the command channel of each field of a write. */
export interface ChannelNaming {
  /** @returns the key of the field's channel in the write record of the device. */
  key: (field: Pick<Field, "key">) => string;
  /** @returns the name of a new command channel for the field. */
  name: (field: Pick<Field, "name">) => string;
}

/**
 * @returns each channel binding of write whose field is in fields, with what its
 * command channel needs. A new channel takes the data type of the binding, or the
 * default of its field when the binding names none or one that the field no longer
 * takes.
 */
const commandChannels = (
  fields: Field[],
  write: icd.WriteMessage,
  naming: ChannelNaming,
): [icd.ChannelWriteBinding, Task.CommandChannelSpec][] =>
  write.bindings.flatMap(
    (binding): [icd.ChannelWriteBinding, Task.CommandChannelSpec][] => {
      if (binding.type !== "channel") return [];
      const field = fields.find(({ key }) => key === binding.field);
      // The Core rejects a binding to a field that the message lacks.
      if (field == null) return [];
      const { dataType = "" } = binding;
      const suited = dataType !== "" && encodes(field, dataType);
      return [
        [
          binding,
          {
            propertiesKey: naming.key(field),
            channel: binding.channel,
            name: naming.name(field),
            dataType: bindingDataType(suited ? binding : {}, field),
            dataTypes: DataType.ALL.map((dt) => dt.toString()).filter((dt) =>
              encodes(field, dt),
            ),
          },
        ],
      ];
    },
  );

/**
 * @returns a function that gives what the command channel of each channel binding of a
 * write needs, from the fields of the open ICDs, current with each edit.
 */
export const useCommandChannels = (): ((
  write: { icd: icd.Key; message: icd.WriteMessage },
  naming: ChannelNaming,
) => Task.CommandChannelSpec[]) => {
  const messages = useMessages();
  return ({ icd: key, message }, naming) =>
    commandChannels(
      writeFields(messages.get(key)?.find((m) => m.key === message.message)),
      message,
      naming,
    ).map(([, spec]) => spec);
};

/**
 * Gives each channel binding of write a command channel that its field takes: the one
 * it has, the one that record holds at its key, or a new one. Changes the bindings of
 * write and the channels of record in place.
 */
export const configureChannels = async (
  client: Synnax,
  record: Record<string, channel.Key>,
  write: { icd: icd.Key; message: icd.WriteMessage },
  naming: ChannelNaming,
): Promise<void> => {
  if (!write.message.bindings.some(({ type }) => type === "channel")) return;
  const messages = await retrieveMessages(client, [write.icd]);
  const fields = writeFields(
    messages.get(write.icd)?.find(({ key }) => key === write.message.message),
  );
  for (const [binding, spec] of commandChannels(fields, write.message, naming))
    binding.channel = await Task.configureCommandChannel(client, record, spec);
};
