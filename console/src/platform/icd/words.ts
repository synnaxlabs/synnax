// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration, icd } from "@synnaxlabs/client";

/** A JSON field that can link an enumeration. */
export type Linkable =
  | icd.FloatJSONField
  | icd.IntegerJSONField
  | icd.UnsignedJSONField
  | icd.BooleanJSONField;

const LINKABLE: Record<Linkable["type"], true> = {
  float: true,
  integer: true,
  unsigned: true,
  boolean: true,
};

/** @returns whether the field can link an enumeration. */
export const isLinkable = (field: icd.JSONField): field is Linkable =>
  field.type in LINKABLE;

/** A JSON field whose device uses words for the entries of its enumeration. */
export type Worded = Linkable & { states: icd.States };

/** @returns whether the field links an enumeration and has at least one word. */
export const hasWords = (field: icd.JSONField): field is Worded =>
  isLinkable(field) && field.states != null && field.states.words.length > 0;

/** The raw value that a field of each linkable type stores for an entry value. */
export const RAW_VALUES: Record<
  Linkable["type"],
  (value: number) => number | string | boolean
> = { float: (v) => v, integer: String, unsigned: String, boolean: (v) => v !== 0 };

/**
 * @returns words moved from the entries of one enumeration to the entries of another
 * with the same value, in order. A word whose value no entry of `to` has drops.
 */
export const remapWords = (
  words: icd.Word[],
  from: enumeration.Entry[],
  to: enumeration.Entry[],
): icd.Word[] => {
  const values = new Map(from.map(({ key, value }) => [key, value]));
  return words.flatMap(({ text, entry }) => {
    const value = values.get(entry);
    const next = to.find((e) => e.value === value);
    return next == null ? [] : [{ text, entry: next.key }];
  });
};

/**
 * @returns the word that a write of the value sends: the first word of the entry with
 * the value, or undefined when no word names that entry.
 */
export const wordOf = (
  words: icd.Word[],
  entries: enumeration.Entry[],
  value: number,
): string | undefined => {
  const entry = entries.find((e) => e.value === value);
  return entry == null ? undefined : words.find((w) => w.entry === entry.key)?.text;
};
