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

const UNSAFE_INTEGER_ERROR =
  "Integers must be from -9007199254740991 to 9007199254740991. Set a larger one " +
  "in the ICD editor";

/** A string, or a number, in the text of a JSON document. */
const TOKEN = /"(?:[^"\\]|\\.)*"|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g;

/**
 * @returns whether the text of a JSON document holds an integer that a number cannot
 * hold, which JSON.parse rounds to another integer.
 */
const holdsUnsafeInteger = (text: string): boolean =>
  Array.from(text.matchAll(TOKEN), ([token]) => token).some(
    (token) =>
      !token.startsWith('"') &&
      !/[.eE]/.test(token) &&
      !Number.isSafeInteger(Number(token)),
  );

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
  if (!TYPED_KINDS.has(type) || fallback == null || typeof fallback === "object")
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
 * with a default, and it has no identifier and no length. A JSON payload sends a fixed
 * document when each field has a default that the text of a document holds.
 */
export const formatTyped = (p: icd.Payload): string | null => {
  if (p.format === "text")
    return p.fields.length === 0 ? formatEscaped(p.prefix) : null;
  if (p.format === "binary") {
    if (p.identifier != null || p.length != null || p.fields.length === 0) return null;
    const bytes: number[] = [];
    for (const [i, f] of p.fields.entries()) {
      const fixed =
        f.kind === "unsigned" &&
        f.startBit === i * 8 &&
        f.bitLength === 8 &&
        f.multiplexor == null &&
        f.default != null;
      if (!fixed) return null;
      bytes.push(Number(f.default));
    }
    return formatHexBytes(Uint8Array.from(bytes));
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
 * value of a document with the value as its default.
 */
export const parseTyped = (
  format: payload.Format,
  text: string,
): Parsed<icd.Payload> => {
  const error = { error: ERRORS[format] };
  if (format === "text") {
    const prefix = parseEscaped(text);
    return prefix == null ? error : { value: icd.payloadZ.parse({ format, prefix }) };
  }
  if (format === "binary") {
    const bytes = parseHexBytes(text);
    if (bytes == null) return error;
    const fields = Array.from(bytes, (b, i) =>
      icd.binaryFieldZ.parse({
        kind: "unsigned",
        name: `byte ${i + 1}`,
        startBit: i * 8,
        bitLength: 8,
        default: String(b),
      }),
    );
    return { value: icd.payloadZ.parse({ format, fields }) };
  }
  const document = parseDocument(text);
  if (typeof document !== "object" || document == null || Array.isArray(document))
    return error;
  if (holdsUnsafeInteger(text)) return { error: UNSAFE_INTEGER_ERROR };
  const found = leaves(document, "");
  if (found.length === 0 || found[0].pointer === "") return error;
  const names = fieldNames(found.map(({ pointer }) => pointer));
  const fields = found.map((f, i) => icd.jsonFieldZ.parse({ ...f, name: names[i] }));
  return { value: icd.payloadZ.parse({ format, fields }) };
};

/**
 * @returns typed, with the key and name of each field of held that it keeps: the field
 * at the same position of a binary payload, or at the same pointer of a JSON payload. A
 * text payload keeps each property of held but its prefix.
 */
export const mergeTyped = (held: icd.Payload, typed: icd.Payload): icd.Payload => {
  if (held.format === "text" && typed.format === "text")
    return { ...held, prefix: typed.prefix };
  if (held.format === "binary" && typed.format === "binary")
    return {
      ...held,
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
