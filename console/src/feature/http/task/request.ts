// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { type http, uuid } from "@synnaxlabs/x";

import { ICD } from "@/platform/icd";

/** The method and path of a request. */
export interface Line {
  method: http.Method;
  path: string;
}

const NO_REQUEST: icd.HTTPRequest = icd.httpRequestZ.parse({});

/**
 * @returns the HTTP request of message, or a GET request with an empty path when the
 * message has none.
 */
export const httpOf = (message?: Pick<icd.Message, "http"> | null): icd.HTTPRequest =>
  message?.http ?? NO_REQUEST;

/** @returns whether a message is an HTTP request, which an endpoint sends. */
export const isRequest = (message: Pick<icd.Message, "http">): boolean =>
  message.http != null;

/** @returns the name of a request message, such as `GET /status`, or `GET`. */
export const messageName = ({ method, path }: Line): string =>
  `${method} ${path}`.trim();

/** @returns the name of a message that answers a request, such as `GET /a response`. */
export const replyName = (line: Line): string => `${messageName(line)} response`;

/**
 * @returns the name of an endpoint in a status by the method and the filled path of
 * the request it sends, as the Core and the Driver name it: `endpoint GET /units/3`,
 * or `new GET endpoint` for an empty path.
 */
export const endpointName = ({ method, path }: Line): string =>
  path === "" ? `new ${method} endpoint` : `endpoint ${method} ${path}`;

const BODILESS: ReadonlySet<http.Method> = new Set(["GET", "HEAD", "DELETE"]);

/** @returns whether a request of method sends its body. */
export const sendsBody = (method: http.Method): boolean => !BODILESS.has(method);

/**
 * @returns the message of a write that messages hold in the ICD of icdKey, or undefined
 * when the ICD or the write is absent, or the ICD has no such message.
 */
export const heldOf = (
  messages: ICD.Messages,
  icdKey: icd.Key | undefined,
  write: icd.WriteMessage | undefined,
): icd.Message | undefined =>
  icdKey == null || write == null
    ? undefined
    : messages.get(icdKey)?.find(({ key }) => key === write.message);

/** @returns the string value that bindings give field, or undefined for none. */
const valueOf = (
  bindings: icd.WriteBinding[],
  field: icd.FieldKey,
): string | undefined => {
  const b = bindings.find((binding) => binding.field === field);
  return b?.type === "value" && b.value.type === "string" ? b.value.value : undefined;
};

/**
 * @returns bindings with the string value of field set to value, in the place of the
 * binding of field, or with no binding of field when value is undefined.
 */
const setValue = (
  bindings: icd.WriteBinding[],
  field: icd.FieldKey,
  value: string | undefined,
): icd.WriteBinding[] => {
  if (value == null) return bindings.filter((b) => b.field !== field);
  const next: icd.WriteBinding = {
    type: "value",
    field,
    value: { type: "string", value },
  };
  const i = bindings.findIndex((b) => b.field === field);
  return i < 0 ? [...bindings, next] : bindings.with(i, next);
};

/** A header, query parameter, or path parameter of a request, with its value. */
export interface Parameter {
  /** The key of the parameter. */
  key: icd.FieldKey;
  name: string;
  /** The value that the endpoint gives, or undefined when it sends the default. */
  value?: string;
  /** The value that the request sends when the endpoint gives none. */
  default?: string;
}

/**
 * @returns each parameter of the HTTP request of message at location, with the value
 * that bindings give it.
 */
export const parametersOf = (
  message: Pick<icd.Message, "http"> | undefined,
  bindings: icd.WriteBinding[],
  location: icd.HTTPParameterLocation,
): Parameter[] =>
  httpOf(message)
    .parameters.filter((p) => p.location === location)
    .map(({ key, name, default: fallback }) => ({
      key,
      name,
      value: valueOf(bindings, key),
      default: fallback,
    }));

/** An HTTP request and the bindings of a write of its message. */
export interface Edit {
  http: icd.HTTPRequest;
  bindings: icd.WriteBinding[];
}

/** A row of a table of parameters, as a user types it. */
export interface Row {
  name: string;
  value: string;
}

/**
 * @returns the value that a typed value gives a parameter: none when it is empty, so
 * the request sends the default of the parameter, or else does not send it.
 */
const typedValue = (value: string): string | undefined =>
  value === "" ? undefined : value;

/**
 * @returns bindings with the value that a user types for the parameter of field. A
 * value that the parameter shows now keeps its binding as it is, so an empty value
 * that the endpoint binds stays bound until the user changes it.
 */
const retype = (
  bindings: icd.WriteBinding[],
  field: icd.FieldKey,
  value: string,
): icd.WriteBinding[] =>
  value === (valueOf(bindings, field) ?? "")
    ? bindings
    : setValue(bindings, field, typedValue(value));

/**
 * @returns edit with the parameters of location set to rows. A row edits the name and
 * the value of the parameter at its position, and a row whose value the parameter
 * shows now keeps its binding. Each row past the last parameter makes an open
 * parameter, with no default, and a binding of its value, as the migration of a header
 * or a query parameter does. A changed or new empty value binds nothing.
 */
export const setRows = (
  edit: Edit,
  location: icd.HTTPParameterLocation,
  rows: Row[],
): Edit => {
  const held = edit.http.parameters.filter((p) => p.location === location);
  let { bindings } = edit;
  const parameters = edit.http.parameters.map((p) => {
    const i = held.indexOf(p);
    if (i < 0 || i >= rows.length) return p;
    const { name, value } = rows[i];
    bindings = retype(bindings, p.key, value);
    return name === p.name ? p : { ...p, name };
  });
  const added = rows.slice(held.length).map(({ name, value }) => {
    const p = icd.httpParameterZ.parse({ key: uuid.create(), name, location });
    bindings = setValue(bindings, p.key, typedValue(value));
    return p;
  });
  return { http: { ...edit.http, parameters: [...parameters, ...added] }, bindings };
};

/** @returns edit without the parameter of key and its binding. */
export const removeParameter = (edit: Edit, key: icd.FieldKey): Edit => ({
  http: {
    ...edit.http,
    parameters: edit.http.parameters.filter((p) => p.key !== key),
  },
  bindings: edit.bindings.filter(({ field }) => field !== key),
});

/**
 * @returns bindings with the value that a user types for parameter: none for a changed
 * empty value.
 */
export const typeValue = (
  bindings: icd.WriteBinding[],
  parameter: Pick<Parameter, "key">,
  value: string,
): icd.WriteBinding[] => retype(bindings, parameter.key, value);

/**
 * @returns a new request message of line with a text payload of no fields, which sends
 * no body, named after line with a number when a message in taken has the name, which
 * replies answer.
 */
export const createRequest = (
  line: Line,
  taken: icd.Message[],
  replies: icd.MessageKey[] = [],
): icd.Message => ({
  key: uuid.create(),
  name: ICD.availableName(messageName(line), taken),
  payload: ICD.createPayload("text"),
  replies,
  http: icd.httpRequestZ.parse(line),
});

/**
 * @returns the new name of each message of messages that follows the request of
 * request once its line changes to next: the request when it has the name that its
 * line gives, and each reply of it with the name that replyName gives, each with or
 * without a number. A new name that another message has gets a number.
 */
export const renames = (
  messages: icd.Message[],
  request: icd.Message,
  next: Line,
): Map<icd.MessageKey, string> => {
  const line = httpOf(request);
  const names = new Map<icd.MessageKey, string>();
  const rename = (message: icd.Message, from: string, to: string) => {
    if (from === to || !ICD.namedBy(message.name, from)) return;
    const others = messages
      .filter(({ key }) => key !== message.key)
      .map((m) => ({ ...m, name: names.get(m.key) ?? m.name }));
    names.set(message.key, ICD.availableName(to, others));
  };
  rename(request, messageName(line), messageName(next));
  for (const reply of request.replies) {
    const message = messages.find(({ key }) => key === reply);
    if (message != null) rename(message, replyName(line), replyName(next));
  }
  return names;
};

/**
 * @returns the text of the body of payload for a user to type: {} for a JSON payload
 * with no fields, which sends an empty object, empty for a binary payload with no
 * fields, or null when the body holds more than fixed bytes.
 */
export const bodyText = (payload: icd.Payload): string | null => {
  if (payload.format === "text" || payload.fields.length > 0)
    return ICD.formatTyped(payload);
  return payload.format === "json" ? "{}" : "";
};

/**
 * @returns whether text that a user types may take any format in place of the format
 * of held: held sends no bytes, or it is a JSON payload with no fields.
 */
const takesAnyFormat = (held: icd.Payload): boolean =>
  held.fields.length === 0 &&
  (held.format === "json" || (held.format === "text" && held.prefix === ""));

/** @returns whether text is one JSON object with no members. */
const isEmptyObject = (text: string): boolean => {
  try {
    const document: unknown = JSON.parse(text);
    return (
      typeof document === "object" &&
      document != null &&
      !Array.isArray(document) &&
      Object.keys(document).length === 0
    );
  } catch {
    return false;
  }
};

/**
 * @returns the payload that sends the bytes of text, keeping the fields of held that it
 * keeps, or why text holds none. Text that is empty or only whitespace sends no body: a
 * text payload with no prefix and no fields. Any other text keeps its whitespace. When
 * held sends no body or is a JSON payload with no fields, a JSON object with no members
 * becomes a JSON payload with no fields, other text that is one JSON document a JSON
 * payload, and other text the prefix of a text payload. Else text takes the format of
 * held.
 */
export const parseBody = (held: icd.Payload, text: string): ICD.Parsed<icd.Payload> => {
  if (text.trim() === "")
    return { value: ICD.mergeTyped(held, ICD.createPayload("text")) };
  if (takesAnyFormat(held) && isEmptyObject(text))
    return { value: ICD.mergeTyped(held, ICD.createPayload("json")) };
  let parsed = ICD.parseTyped(held.format, text);
  if (takesAnyFormat(held)) {
    const document = ICD.parseTyped("json", text);
    parsed = "value" in document ? document : ICD.parseTyped("text", text);
  }
  return "error" in parsed ? parsed : { value: ICD.mergeTyped(held, parsed.value) };
};
