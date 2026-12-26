// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DisconnectedError,
  icd,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Status } from "@synnaxlabs/lyra/status";
import { ICD as PICD, Synnax as PSynnax, Task as PTask } from "@synnaxlabs/pluto";
import {
  bounds,
  DataType,
  deep,
  type payload,
  TimeSpan,
  TimeStamp,
  unique,
  uuid,
} from "@synnaxlabs/x";
import type { z } from "zod";

import { bindingDataType, encodes, valueKind } from "@/platform/icd/dataType";
import { ZERO_DEFAULTS } from "@/platform/icd/default";
import {
  appendFields,
  editable,
  type EditParams,
  formatOf,
  type Formats,
  type Inserter,
  useFormats,
  useMessages,
} from "@/platform/icd/Formats";
import { createMessage } from "@/platform/icd/inferred";
import { rawBounds } from "@/platform/icd/range";
import {
  type Field,
  jsonFields,
  type Messages,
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
  };
};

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

/** Keys and names the command channel of each field of a write. */
export interface ChannelNaming {
  /** Where the write sends its message, such as a topic. */
  address: string;
  /** @returns the name of a new command channel for the field. */
  name: (field: Pick<Field, "name">) => string;
}

/** @returns the key of the field's channel in the write record of the device. */
export const propertiesKey = (
  { address }: ChannelNaming,
  { key }: Pick<Field, "key">,
): string => `${address}#${key}`;

/** A write of a task, with how it keys and names the command channels of its fields. */
export interface CommandTarget {
  icd: icd.Key;
  message: icd.WriteMessage;
  naming: ChannelNaming;
  /** A disabled target holds its channels, but gets none. */
  disabled?: boolean;
}

const boundChannels = ({ bindings }: icd.WriteMessage): channel.Key[] =>
  bindings.flatMap((b) => (b.type === "channel" ? [b.channel] : []));

/** @returns the keys in the write record of the device that the bindings read. */
const boundKeys = ({ naming, message }: CommandTarget): string[] =>
  message.bindings.flatMap((b) =>
    b.type === "channel" ? [propertiesKey(naming, { key: b.field })] : [],
  );

/**
 * @returns a function that gives the keys of the channels that record holds at an
 * address for fields that no target has. A channel that a field or a binding of a
 * target holds is never one, and nor is one that a binding of another task on the
 * device holds or reads at its key.
 */
const formerChannels = (
  record: Record<string, channel.Key>,
  targets: { target: CommandTarget; fields: Field[] }[],
  others: CommandTarget[],
): ((address: string) => string[]) => {
  const live = new Set([
    ...targets.flatMap(({ target, fields }) =>
      fields.map((field) => propertiesKey(target.naming, field)),
    ),
    ...others.flatMap(boundKeys),
  ]);
  const held = new Set([
    ...Object.entries(record)
      .filter(([key]) => live.has(key))
      .map(([, ch]) => ch),
    ...[...targets.map(({ target }) => target), ...others].flatMap(({ message }) =>
      boundChannels(message),
    ),
  ]);
  return (address) => {
    const prefix = `${address}#`;
    // A field key holds no #, so a key of another address never passes.
    return Object.entries(record)
      .filter(
        ([key, ch]) =>
          key.startsWith(prefix) &&
          !key.slice(prefix.length).includes("#") &&
          !live.has(key) &&
          !held.has(ch),
      )
      .map(([key]) => key);
  };
};

const fieldsOf = (messages: Messages, { icd: key, message }: CommandTarget): Field[] =>
  writeFields(messages.get(key)?.find((m) => m.key === message.message));

/**
 * @returns each channel binding of each enabled target whose field is in its message,
 * with what its command channel needs, in the order of targets. A new channel takes the
 * data type of the binding, or the default of its field when the binding names none or
 * one that the field no longer takes. A field that is removed and added again keeps the
 * channel that record holds for it, when that channel has the name of a new one. The
 * only field of a message with a channel takes the free channel of the whole message. A
 * field that already has that channel takes its entry away.
 */
const commandChannels = (
  targets: CommandTarget[],
  messages: Messages,
  record: Record<string, channel.Key>,
  others: CommandTarget[],
): [icd.ChannelWriteBinding, Task.CommandChannelSpec][] => {
  const withFields = targets.map((target) => ({
    target,
    fields: fieldsOf(messages, target),
  }));
  const formerAt = formerChannels(record, withFields, others);
  return withFields.flatMap(({ target, fields }) => {
    if (target.disabled === true) return [];
    const { naming, message } = target;
    const wholeKey = propertiesKey(naming, { key: "" });
    const free = formerAt(naming.address);
    const former = free.filter((key) => key !== wholeKey).map((key) => record[key]);
    const alone = boundChannels(message).length === 1 && free.includes(wholeKey);
    return message.bindings.flatMap(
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
              propertiesKey: propertiesKey(naming, field),
              channel: binding.channel,
              name: naming.name(field),
              dataType: bindingDataType(suited ? binding : {}, field),
              dataTypes: DataType.ALL.map((dt) => dt.toString()).filter((dt) =>
                encodes(field, dt),
              ),
              former,
              wholeKey:
                alone || binding.channel === record[wholeKey] ? wholeKey : undefined,
            },
          ],
        ];
      },
    );
  });
};

/** The config of a task that writes to one device, or to none yet. */
interface DeviceConfig {
  device?: string | null;
}

/** Reads the writes of the tasks of one type. */
export interface OthersParams<C extends DeviceConfig> {
  /** Parses the config of a task of the type. */
  config: z.ZodType<C>;
  /**
   * @returns the ICDs of a config whose messages targetsOf reads. Absent, targetsOf
   * reads no messages.
   */
  icdsOf?: (config: C) => icd.Key[];
  /**
   * @returns the writes of a config, keyed and named as its task deploys them.
   * @param messages - The messages of the ICDs that icdsOf gives.
   */
  targetsOf: (config: C, messages: Messages) => CommandTarget[];
}

interface OthersOfParams {
  /** The task to leave out, or null for none. */
  task: task.Key | null;
  device: string;
}

/** @returns the configs of the tasks other than task on device. */
const othersOf = <C extends DeviceConfig>(
  tasks: task.Task[],
  { task: key, device }: OthersOfParams,
  { config }: OthersParams<C>,
): C[] =>
  tasks.flatMap((t) =>
    t.key === key || t.config.device !== device ? [] : [config.parse(t.config)],
  );

/** @returns the ICDs whose messages the targets of configs read. */
const icdsOf = <C extends DeviceConfig>(
  configs: C[],
  { icdsOf: of }: OthersParams<C>,
): icd.Key[] => (of == null ? [] : unique.unique(configs.flatMap(of)));

/**
 * @returns the writes of the other tasks on device of the type of the enclosing task
 * form, current with each change. Suspends until the tasks, and the ICDs that their
 * targets read, load.
 * @throws {ZodError} if the config of such a task does not parse.
 */
export const useOthers = <C extends DeviceConfig>(
  device: string,
  params: OthersParams<C>,
): CommandTarget[] => {
  const key = Task.useKey();
  const type = Form.useFieldValue(Task.formPath.type);
  const tasks = PTask.useMultiple({ where: { type: { eq: type } } });
  const configs = othersOf(tasks, { task: key, device }, params);
  const icds = PICD.useMultiple({ keys: icdsOf(configs, params) });
  const messages: Messages = new Map(icds.map((i) => [i.key, i.messages]));
  return configs.flatMap((config) => params.targetsOf(config, messages));
};

export interface RetrieveOthersParams extends OthersOfParams {
  type: string;
}

/**
 * @returns the writes of the tasks of type on device, other than task.
 * @throws {ZodError} if the config of such a task does not parse.
 */
export const retrieveOthers = async <C extends DeviceConfig>(
  client: Synnax,
  { type, ...rest }: RetrieveOthersParams,
  params: OthersParams<C>,
): Promise<CommandTarget[]> => {
  const configs = othersOf(await client.tasks.retrieve({ type }), rest, params);
  const keys = icdsOf(configs, params);
  const messages = keys.length === 0 ? new Map() : await retrieveMessages(client, keys);
  return configs.flatMap((config) => params.targetsOf(config, messages));
};

/**
 * @returns a function that gives what the command channel of each channel binding of
 * the enabled targets of a task needs, in order, from the fields of the open ICDs,
 * current with each edit, the write record of the device, and the writes of the other
 * tasks on the device.
 */
export const useCommandChannels = (): ((
  targets: CommandTarget[],
  record: Record<string, channel.Key>,
  others: CommandTarget[],
) => Task.CommandChannelSpec[]) => {
  const messages = useMessages();
  return (targets, record, others) =>
    commandChannels(targets, messages, record, others).map(([, spec]) => spec);
};

/**
 * Gives each channel binding of each enabled target a command channel that its field
 * takes, in order: the one it has, the one that record holds at its key, the one that
 * record holds at its address for a field of its name that no target has and no other
 * task uses, the free one of the whole message when no other field has a channel, or a
 * new one. Changes the bindings of targets and the channels of record in place, each as
 * it gets its channel, so a failure keeps the channels given before it.
 * @param others - The writes of the other tasks on the device.
 */
export const configureChannels = async (
  client: Synnax,
  record: Record<string, channel.Key>,
  targets: CommandTarget[],
  others: CommandTarget[],
): Promise<void> => {
  if (!targets.some(({ message }) => boundChannels(message).length > 0)) return;
  const messages = await retrieveMessages(
    client,
    targets.map(({ icd }) => icd),
  );
  const channels = commandChannels(targets, messages, record, others);
  await Task.configureCommandChannels(
    client,
    record,
    channels.map(([, spec]) => spec),
    (i, key) => (channels[i][0].channel = key),
  );
};
