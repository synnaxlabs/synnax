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
import { ICD, Synnax as PSynnax } from "@synnaxlabs/pluto";
import { bounds, deep, payload, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";

import { valueKind } from "@/platform/icd/dataType";
import { ZERO_DEFAULTS } from "@/platform/icd/default";
import {
  appendFields,
  editable,
  type EditParams,
  formatOf,
  type Formats,
  heldMessage,
  type Inserter,
  useFormats,
} from "@/platform/icd/Formats";
import { createMessage } from "@/platform/icd/inferred";
import { rawBounds } from "@/platform/icd/range";
import { type Field, jsonFields, moveBindings, writeFields } from "@/platform/icd/read";
import { Reuse } from "@/platform/icd/reuse";
import { addHomeMessages, type AddHomeMessagesResult } from "@/platform/icd/sources";

const channelBinding = (field: icd.FieldKey): icd.ChannelWriteBinding => ({
  type: "channel",
  field,
  channel: 0,
});

/** @returns the name that deploying gives the command channel of field after prefix. */
export const commandName = (prefix: string, { name }: Pick<Field, "name">): string =>
  `${prefix}_${channel.escapeInvalidName(name)}_cmd`;

const unbindField = (b: icd.WriteBinding): icd.WriteBinding =>
  b.type === "channel" ? { ...b, channel: 0 } : b;

/** @returns message with no command channels, so deploying gives each field a new one. */
export const unbind = (message: icd.WriteMessage): icd.WriteMessage => ({
  ...message,
  bindings: message.bindings.map(unbindField),
  disabledBindings: message.disabledBindings.map(unbindField),
});

/** @returns write with binding in place of the one that its field has, on or off. */
export const withBinding = (
  { bindings, disabledBindings, ...write }: icd.WriteMessage,
  binding: icd.WriteBinding,
): icd.WriteMessage => {
  const i = bindings.findIndex(({ field }) => field === binding.field);
  return {
    ...write,
    bindings: i < 0 ? [...bindings, binding] : bindings.with(i, binding),
    disabledBindings: disabledBindings.filter(({ field }) => field !== binding.field),
  };
};

/**
 * @returns write with the field on a channel: the one that it had when it was switched
 * off, else a new one.
 */
export const withChannel = (
  write: icd.WriteMessage,
  field: icd.FieldKey,
): icd.WriteMessage =>
  withBinding(
    write,
    write.disabledBindings.find((b) => b.field === field && b.type === "channel") ??
      channelBinding(field),
  );

/**
 * @returns write with the field switched off, so it sends its default. It keeps its
 * channel or fixed value for when it is on again.
 */
export const withDefault = (
  write: icd.WriteMessage,
  field: icd.FieldKey,
): icd.WriteMessage => {
  const binding = write.bindings.find((b) => b.field === field);
  if (binding == null) return write;
  return {
    ...write,
    bindings: write.bindings.filter((b) => b !== binding),
    disabledBindings: [...write.disabledBindings, binding],
  };
};

/** @returns write with nothing of the field, for a field that leaves its message. */
export const withoutField = (
  write: icd.WriteMessage,
  field: icd.FieldKey,
): icd.WriteMessage => ({
  ...write,
  bindings: write.bindings.filter((b) => b.field !== field),
  disabledBindings: write.disabledBindings.filter((b) => b.field !== field),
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

/** @returns the number in b nearest zero, or zero when b holds none. */
const nearZero = (b: bounds.Bounds): number =>
  b.lower > b.upper ? 0 : bounds.clamp(b, 0);

/** @returns the whole numbers of b, at or above floor. */
const whole = ({ lower, upper }: bounds.Bounds, floor = -Infinity): bounds.Bounds => ({
  lower: Math.max(Math.ceil(lower), floor),
  upper: Math.floor(upper),
});

const INITIAL_VALUES: {
  [K in payload.Kind]: (
    field: Field,
    start?: number,
  ) => Extract<icd.WriteValue, { type: K }>;
} = {
  float: (f, start) => ({ type: "float", value: start ?? nearZero(rawBounds(f)) }),
  integer: (f, start) => ({
    type: "integer",
    value: String(start ?? nearZero(whole(rawBounds(f)))),
  }),
  unsigned: (f, start) => ({
    type: "unsigned",
    value: String(start ?? nearZero(whole(rawBounds(f), 0))),
  }),
  string: () => ({ type: "string", value: "" }),
  boolean: (_, start) => ({ type: "boolean", value: start != null && start !== 0 }),
  timestamp: () => ({
    type: "timestamp",
    value: TimeStamp.now().truncate(TimeSpan.SECOND),
  }),
  json: () => ({ type: "json", value: "null" }),
  uuid: () => ({ type: "uuid", value: uuid.create() }),
  bytes: () => ({ type: "bytes", value: "" }),
};

/**
 * @returns the fixed value that field starts with: start, the value of the first entry
 * of a field with words, or else one the Core accepts when one fits.
 */
export const initialValue = (field: Field, start?: number): icd.WriteValue =>
  INITIAL_VALUES[valueKind(field)](field, start);

/**
 * @returns the write of message as a request, which takes no channels: a fixed value
 * for each field that it sends with no default.
 */
export const request = (message: icd.Message): icd.WriteMessage => {
  const never = unsentOf(message, []);
  return {
    message: message.key,
    bindings: writeFields(message)
      .filter(({ key, default: fallback }) => fallback == null && !never.has(key))
      .map((field) => ({
        type: "value",
        field: field.key,
        value: initialValue(field),
      })),
    disabledBindings: [],
  };
};

/**
 * @returns write with the channel of each field in never switched off, and a channel on
 * each other field of fields that has no default and no binding.
 */
const complete = (
  write: icd.WriteMessage,
  fields: Field[],
  never: Set<icd.FieldKey>,
): icd.WriteMessage => {
  const { bindings } = write;
  const bound = new Set(bindings.map(({ field }) => field));
  const idle = bindings.filter((b) => b.type === "channel" && never.has(b.field));
  const next = {
    ...write,
    bindings: bindings.filter((b) => !idle.includes(b)),
    disabledBindings: [
      ...write.disabledBindings,
      ...idle.filter((b) => b.type === "channel" && b.channel !== 0),
    ],
  };
  return fields
    .filter((f) => !never.has(f.key) && f.default == null && !bound.has(f.key))
    .reduce((w, { key }) => withChannel(w, key), next);
};

/**
 * @returns write, changed to suit the fields that the multiplexors of message select:
 * no channel on a field that a fixed multiplexor never selects, and a channel on each
 * selected field with no default and no binding. An edit of a multiplexor applies it,
 * so the edit leaves a write that the Core accepts. A field that is selected again gets
 * the channel that it had.
 */
export const select = (
  message: icd.Message,
  write: icd.WriteMessage,
): icd.WriteMessage =>
  complete(write, writeFields(message), unsentOf(message, write.bindings));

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
 * bindings has one: the first field that it sends and that selects no other field, else
 * the first field that it sends. A multiplexor on a channel can select each of its
 * fields, so each would need a channel or a default.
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
 * @returns the write of message with bindings, without the binding of a field that
 * message lacks. A field that a fixed multiplexor never selects takes no channel. Each
 * other field with no default and no binding takes a channel. When no field takes one,
 * the field of channelField does, because the Core refuses a message that binds no
 * channels.
 */
const suit = (bindings: icd.WriteBinding[], message: icd.Message): icd.WriteMessage => {
  const fields = writeFields(message);
  const keys = new Set(fields.map(({ key }) => key));
  const kept = bindings.filter(({ field }) => keys.has(field));
  const suited = complete(
    { message: message.key, bindings: kept, disabledBindings: [] },
    fields,
    unsentOf(message, kept),
  );
  const first = channelField(message, kept);
  if (first == null || suited.bindings.some(({ type }) => type === "channel"))
    return suited;
  return {
    ...suited,
    bindings: [
      channelBinding(first.key),
      ...suited.bindings.filter((b) => b.field !== first.key),
    ],
  };
};

type ValueMatch = Exclude<icd.JSONMatch, { type: "present" }>;

/** @returns rule's value as a value of field, or undefined if field cannot hold it. */
const ruleValue = (
  rule: ValueMatch,
  field: icd.JSONField,
): icd.WriteValue | undefined => {
  const numeric = payload.isNumber(rule.type) && payload.isNumber(field.type);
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
  return suit([...fixed, ...channels], message);
};

/**
 * Appends each of fields at a pointer that no field of message covers, with the zero of
 * its type as its default when it has none, so each other write of the message still
 * sends it.
 * @returns the fields it appends.
 */
const append = (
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
  /** The name, the fields, and the HTTP request of each message to add. */
  messages: { name: string; fields: icd.JSONField[]; http?: icd.HTTPRequest }[];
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
  const { payload } = ICD.formPath.messages[message.key];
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

export interface ReuseParams {
  client: Synnax;
  /** The open forms of the ICDs. */
  formats: Formats;
  /** The held message to send. Its ICD must have an open form. */
  fit: Reuse.HeldFit;
  /** The fields that the target sends, as a sample of its topic infers them. */
  fields: icd.JSONField[];
}

/**
 * @returns the write of the held message of fit, as send gives it. The message gains
 * each of fields that it lacks. Each field of the message at a pointer of fields takes
 * a channel, but a timestamp sends the time of each write.
 */
export const reuse = async ({
  client,
  formats,
  fit,
  fields,
}: ReuseParams): Promise<icd.WriteMessage> => {
  const form = formatOf(formats, fit.icd);
  const messageOf = (): icd.Message => {
    const message = form.value().messages.find(({ key }) => key === fit.message.key);
    if (message == null) throw new Error(`The ICD no longer has ${fit.message.name}`);
    return message;
  };
  append(form, messageOf(), fields);
  const message = messageOf();
  const bound = jsonFields(message)
    .filter(
      (f) =>
        f.type !== "timestamp" &&
        fields.some(({ pointer }) => Reuse.covers(f, pointer)),
    )
    .map(({ key }) => key);
  return await send({ client, formats, icd: fit.icd, message, bound });
};

/**
 * @returns write, a new write of next, with the command channels that before, a write of
 * prior, has for the fields at the same pointers.
 */
export const keepChannels = (
  write: icd.WriteMessage,
  next: icd.Message,
  before: icd.WriteMessage,
  prior: icd.Message,
): icd.WriteMessage => {
  const kept = moveBindings(
    [...before.bindings, ...before.disabledBindings],
    prior,
    next,
  ).filter(({ type }) => type === "channel");
  return {
    ...write,
    bindings: write.bindings.map((b) =>
      b.type === "channel" ? (kept.find(({ field }) => field === b.field) ?? b) : b,
    ),
  };
};

/** What sends a message, before a pick changes its format. */
interface Sender {
  icd?: icd.Key;
  message?: icd.WriteMessage;
}

/**
 * @returns a function that sends the message of a format pick, as send does, then
 * calls onSent with its write. The write keeps the command channels of from for the
 * fields at the same pointers. A failure shows an error status.
 */
export const usePick = (): ((
  from: Sender,
  key: icd.Key,
  message: icd.Message,
  onSent: (write: icd.WriteMessage) => void,
) => void) => {
  const client = PSynnax.use();
  const formats = useFormats();
  const handleError = Status.useErrorHandler();
  return (from, key, message, onSent) =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      const prior =
        from.icd == null || from.message == null
          ? undefined
          : heldMessage(formats, from.icd, from.message.message);
      const write = await send({ client, formats, icd: key, message });
      onSent(
        prior == null || from.message == null
          ? write
          : keepChannels(write, message, from.message, prior),
      );
    }, "Failed to pick message format");
};

const createMessages = (
  messages: AddMessagesParams["messages"],
  taken: icd.Message[],
): icd.Message[] => {
  const created: icd.Message[] = [];
  for (const { name, fields, http } of messages) {
    const message = createMessage(name, fields.map(sendWriteTime), [
      ...taken,
      ...created,
    ]);
    created.push(http == null ? message : { ...message, http });
  }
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
