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
  /** Runs the check only when it returns true. */
  when?: (payload: z.core.ParsePayload) => boolean;
}

const codePoints = (value: string): number => [...value].length;

/**
 * @returns a check for `.check()` that rejects a string with fewer than `min` Unicode
 * code points. Zod's own `.min()` counts UTF-16 code units.
 */
export const minLength = (
  min: number,
  params?: LengthParams,
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => codePoints(value) >= min, {
    error: `must be at least ${min} characters long`,
    ...params,
  });

/**
 * @returns a check for `.check()` that rejects a string with more than `max` Unicode
 * code points. Zod's own `.max()` counts UTF-16 code units.
 */
export const maxLength = (
  max: number,
  params?: LengthParams,
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => codePoints(value) <= max, {
    error: `must be at most ${max} characters long`,
    ...params,
  });

/** @returns a check for `.check()` that rejects bytes with fewer than `min` bytes. */
export const minBytes = (min: number): z.core.$ZodCheck<Uint8Array> =>
  z.refine<Uint8Array>(
    (value) => value.length >= min,
    `must be at least ${min} bytes long`,
  );

/** @returns a check for `.check()` that rejects bytes with more than `max` bytes. */
export const maxBytes = (max: number): z.core.$ZodCheck<Uint8Array> =>
  z.refine<Uint8Array>(
    (value) => value.length <= max,
    `must be at most ${max} bytes long`,
  );

const encoder = new TextEncoder();

/**
 * @returns a check for `.check()` that rejects a string whose UTF-8 encoding holds more
 * than `max` bytes.
 */
export const maxUTF8Bytes = (
  max: number,
  params?: LengthParams,
): z.core.$ZodCheck<string> =>
  z.refine<string>((value) => encoder.encode(value).length <= max, {
    error: `must be at most ${max} bytes long`,
    ...params,
  });
