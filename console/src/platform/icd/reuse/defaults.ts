// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { map } from "@synnaxlabs/x";

import { parseDefault } from "@/platform/icd/default";
import type { ReadField } from "@/platform/icd/inferred";

/** The text of the Default input of each picked field, by shape key, then pointer. */
export type FieldDefaults = Map<string, Map<string, string>>;

/**
 * The Default input of each field that an add creates and that takes a default, by
 * shape key, then pointer. Each says why its text spells no default, or is undefined
 * when the text spells one or is empty.
 */
export type Inputs = Map<string, Map<string, string | undefined>>;

/** A Default input whose text spells no default of its field. */
export interface Problem {
  topic: string;
  shape: string;
  pointer: string;
  /** Says why the text spells no default. */
  message: string;
}

/** A request to focus the Default input of the field at pointer of a shape of topic. */
export interface Focus {
  topic: string;
  shape: string;
  pointer: string;
  /** Counts the requests, so each new one focuses the input again. */
  request: number;
}

/**
 * @returns field with the default that the Default input at pointer of the shape with
 * the key shape spells, or field as it is when the text spells none. Adds the input to
 * inputs.
 */
export const withInput = (
  { field, enumeration }: ReadField,
  shape: string,
  pointer: string,
  defaults: FieldDefaults,
  inputs: Inputs,
): icd.JSONField => {
  const text = defaults.get(shape)?.get(pointer) ?? "";
  const shown = map.getOrInsert(inputs, shape, () => new Map());
  // One input can give its text to fields of both passes. The first problem stays.
  try {
    const parsed = parseDefault(field, text, enumeration?.entries);
    if (!shown.has(pointer)) shown.set(pointer, undefined);
    return parsed;
  } catch (e) {
    if (shown.get(pointer) == null)
      shown.set(pointer, e instanceof Error ? e.message : String(e));
    return field;
  }
};

/**
 * @returns defaults with the text of the Default input of the field at pointer of a
 * shape of topic. Empty text drops it.
 */
export const withDefault = (
  defaults: Map<string, FieldDefaults>,
  topic: string,
  shape: string,
  pointer: string,
  text: string,
): Map<string, FieldDefaults> => {
  const ofShape = new Map(defaults.get(topic)?.get(shape));
  if (text === "") ofShape.delete(pointer);
  else ofShape.set(pointer, text);
  const ofTopic: FieldDefaults = new Map(defaults.get(topic));
  ofTopic.set(shape, ofShape);
  return new Map(defaults).set(topic, ofTopic);
};

/**
 * @returns the first Default input, of the inputs of each topic, whose text spells no
 * default, if any.
 */
export const findProblem = (inputs: Map<string, Inputs>): Problem | undefined => {
  for (const [topic, shapes] of inputs)
    for (const [shape, pointers] of shapes)
      for (const [pointer, message] of pointers)
        if (message != null) return { topic, shape, pointer, message };
  return undefined;
};
