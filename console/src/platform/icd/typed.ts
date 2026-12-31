// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { json, type payload } from "@synnaxlabs/x";

import { fieldNames } from "@/platform/icd/fieldNames";
import {
  formatEscaped,
  formatHexBytes,
  type Parsed,
  parseEscaped,
  parseHexBytes,
} from "@/platform/icd/FormattedField";

const ERRORS: Record<payload.Format, string> = {
  binary: "Bytes must be pairs of hex digits, such as 01 03",
  text: "Text must use escapes such as \\n or \\x1F",
  json: 'JSON must be an object, such as {"op":"read"}',
};

const CAN_ERROR = "A CAN frame must be an ID and bytes, such as 7DF#02 01 0D";

/** The largest 11-bit and 29-bit CAN identifiers. */
const MAX_STANDARD_ID = 0x7ff;
const MAX_EXTENDED_ID = 0x1fffffff;

/** The most bytes that a classic CAN frame and a CAN FD frame hold. */
const MAX_CLASSIC_LENGTH = 8;
const MAX_FD_LENGTH = 64;

/**
 * @returns the bytes of fields, or null when a field is not one unsigned byte after the
 * last, with a default.
 */
const fixedBytes = (fields: icd.BinaryField[]): Uint8Array | null => {
  if (fields.length === 0) return null;
  const bytes: number[] = [];
  for (const [i, f] of fields.entries()) {
    const fixed =
      f.kind === "unsigned" &&
      f.startBit === i * 8 &&
      f.bitLength === 8 &&
      f.multiplexor == null &&
      f.default != null;
    if (!fixed) return null;
    bytes.push(Number(f.default));
  }
  return Uint8Array.from(bytes);
};

/** @returns the binary fields of bytes, one unsigned byte field each. */
const byteFields = (bytes: Uint8Array): icd.BinaryField[] =>
  Array.from(bytes, (b, i) =>
    icd.binaryFieldZ.parse({
      kind: "unsigned",
      name: `byte ${i + 1}`,
      startBit: i * 8,
      bitLength: 8,
      default: String(b),
    }),
  );

/**
 * @returns the frame of a CAN identifier as the can-utils tools write it: 3 hex digits
 * of a standard ID or 8 of an extended one, then # and the bytes, or ## and a digit of
 * flags for a CAN FD frame.
 */
const formatCAN = (id: icd.CANIdentifier, bytes: Uint8Array): string => {
  const digits = id.id
    .toString(16)
    .toUpperCase()
    .padStart(id.extended ? 8 : 3, "0");
  const flags = id.fd ? `#${id.bitrateSwitched ? 1 : 0} ` : "";
  return `${digits}#${flags}${formatHexBytes(bytes)}`;
};

const CAN_FRAME = /^\s*([0-9a-f]+)#(#([0-9a-f]))?(.*)$/i;

const parseCAN = (text: string): Parsed<icd.Payload> => {
  const match = CAN_FRAME.exec(text);
  if (match == null) return { error: CAN_ERROR };
  const [, digits, fd, flags, data] = match;
  if (digits.length !== 3 && digits.length !== 8)
    return { error: "A CAN ID must be 3 hex digits, or 8 for an extended ID" };
  const id = parseInt(digits, 16);
  const extended = digits.length === 8;
  const max = extended ? MAX_EXTENDED_ID : MAX_STANDARD_ID;
  if (id > max)
    return {
      error: `${extended ? "A 29-bit" : "An 11-bit"} CAN ID is at most ${max.toString(16).toUpperCase()}`,
    };
  const bytes = parseHexBytes(data.replaceAll(".", ""));
  if (bytes == null) return { error: CAN_ERROR };
  const most = fd == null ? MAX_CLASSIC_LENGTH : MAX_FD_LENGTH;
  if (bytes.length > most)
    return {
      error: `A ${fd == null ? "classic CAN" : "CAN FD"} frame holds at most ${most} bytes`,
    };
  const identifier = icd.canIdentifierZ.parse({
    type: "can",
    id,
    extended,
    fd: fd != null,
    bitrateSwitched: fd != null && (parseInt(flags, 16) & 1) === 1,
  });
  return {
    value: icd.payloadZ.parse({
      format: "binary",
      identifier,
      fields: byteFields(bytes),
    }),
  };
};

const UNSAFE_INTEGER_ERROR =
  "Integers must be from -9007199254740991 to 9007199254740991. Set a larger one " +
  "in the ICD editor.";

const NON_FINITE_ERROR = "Numbers must be finite, as JSON holds no NaN or Infinity";

/** A string, or a number, in the text of a JSON document. */
const TOKEN = /"(?:[^"\\]|\\.)*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g;

const numbersOf = (text: string): string[] =>
  Array.from(text.matchAll(TOKEN), ([token]) => token).filter(
    (token) => !token.startsWith('"'),
  );

/**
 * @returns whether the text of a JSON document holds an integer that a number cannot
 * hold, which JSON.parse rounds to another integer.
 */
const holdsUnsafeInteger = (text: string): boolean =>
  numbersOf(text).some(
    (token) => !/[.eE]/.test(token) && !Number.isSafeInteger(Number(token)),
  );

/**
 * @returns whether the text of a JSON document holds a number past the largest float,
 * which JSON.parse turns into Infinity.
 */
const holdsNonFinite = (text: string): boolean =>
  numbersOf(text).some((token) => !Number.isFinite(Number(token)));

/** The kinds of a JSON field whose default the text of a document can hold. */
const TYPED_KINDS = new Set<string>([
  "string",
  "integer",
  "unsigned",
  "float",
  "boolean",
  "json",
]);

const escapeToken = (token: string): string =>
  token.replaceAll("~", "~0").replaceAll("/", "~1");

type Leaf = Omit<icd.JSONField, "key" | "name">;

/**
 * @returns a field for each value in value that holds no object with keys. An array,
 * null, or an empty object is one field of the json kind.
 */
const leaves = (value: unknown, pointer: string): Leaf[] => {
  if (typeof value === "object" && value != null && !Array.isArray(value)) {
    const entries = Object.entries(value);
    if (entries.length > 0)
      return entries.flatMap(([k, v]) => leaves(v, `${pointer}/${escapeToken(k)}`));
  }
  const base = { pointer, scale: 1, offset: 0, units: "" };
  if (typeof value === "string") return [{ ...base, type: "string", default: value }];
  if (typeof value === "boolean") return [{ ...base, type: "boolean", default: value }];
  if (typeof value === "number")
    return [
      Number.isSafeInteger(value)
        ? { ...base, type: "integer", default: String(value) }
        : { ...base, type: "float", default: value },
    ];
  return [{ ...base, type: "json", default: JSON.stringify(value) }];
};

/** A document as a tree of objects, with the JSON text of each leaf. */
type Node = string | Map<string, Node>;

const textOf = (field: icd.JSONField): string | null => {
  const { type, default: fallback } = field;
  if (
    !TYPED_KINDS.has(type) ||
    fallback == null ||
    typeof fallback === "object" ||
    (typeof fallback === "number" && !Number.isFinite(fallback))
  )
    return null;
  if (type === "string") return JSON.stringify(fallback);
  return String(fallback);
};

const serialize = (node: Node): string =>
  typeof node === "string"
    ? node
    : `{${Array.from(node, ([k, v]) => `${JSON.stringify(k)}:${serialize(v)}`).join(",")}}`;

/** @returns the document that fields send, or null when one has no default. */
const documentOf = (fields: icd.JSONField[]): string | null => {
  const root: Map<string, Node> = new Map();
  for (const field of fields) {
    const text = textOf(field);
    const tokens = json.parsePointer(field.pointer);
    if (text == null || tokens.length === 0) return null;
    let node = root;
    for (const token of tokens.slice(0, -1)) {
      const next = node.get(token) ?? new Map<string, Node>();
      if (typeof next === "string") return null;
      node.set(token, next);
      node = next;
    }
    const last = tokens[tokens.length - 1];
    if (node.has(last)) return null;
    node.set(last, text);
  }
  return serialize(root);
};

/**
 * @returns the text that a user types for the bytes of payload, or null when payload
 * holds more than fixed bytes. A text payload with no fields sends its prefix. A
 * binary payload sends fixed bytes when each field is one unsigned byte after the last,
 * with a default, and it has no length. Where identifier is "can", the bytes follow the
 * CAN ID of the payload, as in 7DF#02 01 0D, and a payload with no CAN ID, a mask, or a
 * transport of several frames holds more than fixed bytes. Elsewhere, a payload with an
 * identifier does. A JSON payload sends a fixed document when each field has a default
 * that the text of a document holds.
 */
export const formatTyped = (
  p: icd.Payload,
  identifier?: icd.IdentifierType,
): string | null => {
  if (p.format === "text")
    return p.fields.length === 0 ? formatEscaped(p.prefix) : null;
  if (p.format === "binary") {
    if (p.length != null) return null;
    const bytes = fixedBytes(p.fields);
    if (bytes == null) return null;
    if (identifier !== "can")
      return p.identifier == null ? formatHexBytes(bytes) : null;
    const id = p.identifier;
    if (id?.type !== "can" || id.mask != null || id.transport.type !== "frame")
      return null;
    return formatCAN(id, bytes);
  }
  if (p.fields.length === 0) return null;
  return documentOf(p.fields);
};

const parseDocument = (text: string): unknown => {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
};

/**
 * @returns the payload of format that sends the bytes of text, or why text holds none:
 * a text payload with text as its prefix, a binary payload with an unsigned byte field
 * for each byte with the byte as its default, or a JSON payload with a field for each
 * value of a document with the value as its default. Where identifier is "can", text
 * starts with a CAN ID as the can-utils tools write it: 7DF#02 01 0D for a standard ID,
 * 18DB33F1#02 01 0D for an extended one, and 7DF##1 02 01 0D for a CAN FD frame that
 * switches its bitrate.
 */
export const parseTyped = (
  format: payload.Format,
  text: string,
  identifier?: icd.IdentifierType,
): Parsed<icd.Payload> => {
  const error = { error: ERRORS[format] };
  if (format === "text") {
    const prefix = parseEscaped(text);
    return prefix == null ? error : { value: icd.payloadZ.parse({ format, prefix }) };
  }
  if (format === "binary") {
    if (identifier === "can") return parseCAN(text);
    const bytes = parseHexBytes(text);
    if (bytes == null) return error;
    return { value: icd.payloadZ.parse({ format, fields: byteFields(bytes) }) };
  }
  const document = parseDocument(text);
  if (typeof document !== "object" || document == null || Array.isArray(document))
    return error;
  if (holdsUnsafeInteger(text)) return { error: UNSAFE_INTEGER_ERROR };
  if (holdsNonFinite(text)) return { error: NON_FINITE_ERROR };
  const found = leaves(document, "");
  if (found.length === 0 || found[0].pointer === "") return error;
  const names = fieldNames(found.map(({ pointer }) => pointer));
  const fields = found.map((f, i) => icd.jsonFieldZ.parse({ ...f, name: names[i] }));
  return { value: icd.payloadZ.parse({ format, fields }) };
};

/**
 * @returns typed, with the key and name of each field of held that it keeps: the field
 * at the same position of a binary payload, or at the same pointer of a JSON payload. A
 * binary payload takes the identifier of typed, such as the CAN ID of a typed CAN
 * frame. A text payload keeps each property of held but its prefix.
 */
export const mergeTyped = (held: icd.Payload, typed: icd.Payload): icd.Payload => {
  if (held.format === "text" && typed.format === "text")
    return { ...held, prefix: typed.prefix };
  if (held.format === "binary" && typed.format === "binary")
    return {
      ...held,
      identifier: typed.identifier,
      fields: typed.fields.map((f, i) => {
        const kept = held.fields.at(i);
        return kept == null ? f : { ...f, key: kept.key, name: kept.name };
      }),
    };
  if (held.format === "json" && typed.format === "json")
    return {
      ...held,
      fields: typed.fields.map((f) => {
        const kept = held.fields.find(({ pointer }) => pointer === f.pointer);
        return kept == null ? f : { ...f, key: kept.key, name: kept.name };
      }),
    };
  return typed;
};
