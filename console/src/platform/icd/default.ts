// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type enumeration, icd } from "@synnaxlabs/client";
import { payload, TimeStamp, uuid } from "@synnaxlabs/x";

import { hasWords, RAW_VALUES } from "@/platform/icd/words";

type Type = icd.JSONField["type"];

type Default<T extends Type> = NonNullable<
  Extract<icd.JSONField, { type: T }>["default"]
>;

const BASE64 = /^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/;

const PARSERS: { [T in Type]: (text: string) => Default<T> } = {
  float: (text) => {
    const value = Number(text);
    if (text.trim() === "" || !Number.isFinite(value))
      throw new Error("Enter a number.");
    return value;
  },
  integer: (text) => {
    const result = payload.integerZ.safeParse(text.trim());
    if (!result.success) throw new Error("Enter a whole number.");
    return result.data;
  },
  unsigned: (text) => {
    const result = payload.unsignedZ.safeParse(text.trim());
    if (!result.success) throw new Error("Enter a whole number of 0 or more.");
    return result.data;
  },
  string: (text) => text,
  bytes: (text) => {
    if (!BASE64.test(text)) throw new Error("Enter base64.");
    return text;
  },
  boolean: (text) => {
    const word = text.trim().toLowerCase();
    if (word !== "true" && word !== "false") throw new Error("Enter true or false.");
    return word === "true";
  },
  timestamp: (text) => {
    // parse reads only date text, so a person who types "2026" gets an error, not 1970.
    const value = TimeStamp.parse(text.trim());
    if (value == null) throw new Error("Enter a date.");
    return { type: "constant", value };
  },
  uuid: (text) => {
    const result = icd.uuidDefaultZ.safeParse({ type: "constant", value: text.trim() });
    if (!result.success) throw new Error("Enter a UUID.");
    return result.data;
  },
  json: (text) => {
    try {
      JSON.parse(text);
    } catch (cause) {
      throw new Error("Enter JSON.", { cause });
    }
    return text;
  },
};

/**
 * The default that a written field of each type takes when it gains one: zero, false,
 * empty, null JSON, a random UUID, or the time of each write.
 */
export const ZERO_DEFAULTS: { [T in Type]: Default<T> } = {
  float: 0,
  integer: "0",
  unsigned: "0",
  string: "",
  boolean: false,
  timestamp: { type: "now" },
  uuid: { type: "random" },
  json: "null",
  bytes: "",
};

/**
 * ZERO_DEFAULTS with only constant defaults, which fill a read as well as a write: the
 * Unix epoch and the nil UUID.
 */
export const CONSTANT_ZERO_DEFAULTS: typeof ZERO_DEFAULTS = {
  ...ZERO_DEFAULTS,
  timestamp: { type: "constant", value: TimeStamp.ZERO },
  uuid: { type: "constant", value: uuid.ZERO },
};

/**
 * @returns field with the constant default that text spells, or field as it is when
 * text is empty. A string field with enum values also takes the label of a value. A
 * field with words takes only a word, and stores the value of its entry in entries.
 * @throws an Error that says what to enter when text spells no default of the field.
 */
export const parseDefault = (
  field: icd.JSONField,
  text: string,
  entries: enumeration.Entry[] = [],
): icd.JSONField => {
  if (text === "") return field;
  if (hasWords(field)) {
    const { words } = field.states;
    const word = words.find((w) => w.text === text);
    if (word == null)
      throw new Error(`Enter one of: ${words.map((w) => w.text).join(", ")}.`);
    const entry = entries.find(({ key }) => key === word.entry);
    if (entry == null) throw new Error(`No entry has the word ${text}.`);
    const value = RAW_VALUES[field.type](entry.value);
    return icd.jsonFieldZ.parse({ ...field, default: value });
  }
  const mapped =
    field.type === "string"
      ? field.enumValues.find(({ label }) => label === text)?.value
      : undefined;
  const value: unknown = PARSERS[field.type](mapped ?? text);
  return icd.jsonFieldZ.parse({ ...field, default: value });
};
