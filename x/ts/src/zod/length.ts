// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

/** The params of a length check. */
export interface LengthParams {
  /** Names the field at the start of the message, as in "Name must be ...". */
  label?: string;
  /** Runs the check only when it returns true. */
  when?: (payload: z.core.ParsePayload) => boolean;
}

const lengthMessage = (
  label: string | undefined,
  bound: "least" | "most",
  count: number,
  unit: "characters" | "bytes",
): string => {
  const message = `must be at ${bound} ${count} ${unit} long`;
  return label == null ? message : `${label} ${message}`;
};

const codePoints = (value: string): number => [...value].length;

/**
 * @returns a check for `.check()` that rejects a string with fewer than `min` Unicode
 * code points. Zod's own `.min()` counts UTF-16 code units.
 */
export const minLength = (
  min: number,
  { label, when }: LengthParams = {},
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => codePoints(value) >= min, {
    error: lengthMessage(label, "least", min, "characters"),
    when,
  });

/**
 * @returns a check for `.check()` that rejects a string with more than `max` Unicode
 * code points. Zod's own `.max()` counts UTF-16 code units.
 */
export const maxLength = (
  max: number,
  { label, when }: LengthParams = {},
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => codePoints(value) <= max, {
    error: lengthMessage(label, "most", max, "characters"),
    when,
  });

/** @returns a check for `.check()` that rejects bytes with fewer than `min` bytes. */
export const minBytes = (
  min: number,
  { label, when }: LengthParams = {},
): z.core.$ZodCheck<Uint8Array> =>
  z.refine<Uint8Array>((value) => value.length >= min, {
    error: lengthMessage(label, "least", min, "bytes"),
    when,
  });

/** @returns a check for `.check()` that rejects bytes with more than `max` bytes. */
export const maxBytes = (
  max: number,
  { label, when }: LengthParams = {},
): z.core.$ZodCheck<Uint8Array> =>
  z.refine<Uint8Array>((value) => value.length <= max, {
    error: lengthMessage(label, "most", max, "bytes"),
    when,
  });

const encoder = new TextEncoder();

/**
 * @returns a check for `.check()` that rejects a string whose UTF-8 encoding holds more
 * than `max` bytes.
 */
export const maxUTF8Bytes = (
  max: number,
  { label, when }: LengthParams = {},
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => encoder.encode(value).length <= max, {
    error: lengthMessage(label, "most", max, "bytes"),
    when,
  });
