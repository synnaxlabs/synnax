// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { _check, type $ZodCheck, type ParsePayload } from "zod/v4/core";

// cspell:ignore onattach

/**
 * @returns a check for an object schema that adds an issue with the message to the low
 * key when its number is above the number of the high key.
 */
export const atMost =
  <L extends string, H extends string>(low: L, high: H, message: string) =>
  (ctx: ParsePayload<Record<L | H, number>>): void => {
    const { value, issues } = ctx;
    if (value[low] <= value[high]) return;
    issues.push({
      continue: true,
      code: "custom",
      input: value,
      message,
      path: [low],
    });
  };

/**
 * @returns a check for an object schema that fits the defaults of two numbers to a rule
 * that keeps the low key at or below the high key. When the input holds one of the two
 * and the default of the other would break the rule, the other takes the given number.
 * It changes no number that the input holds, and adds no issue. A schema that extends
 * the object keeps the check, which then fits the defaults of that schema.
 */
export const fitDefaults = <L extends string, H extends string>(
  low: L,
  high: H,
): $ZodCheck<Record<L | H, number>> => {
  // A check sees the output, where a default looks like a given number, so each schema
  // that holds the check records the input of its parse.
  const inputs = new WeakMap<object, unknown>();
  const check = _check<Record<L | H, number>>((ctx) => {
    const { value, issues } = ctx;
    if (issues.length > 0 || value[low] <= value[high]) return;
    if (!inputs.has(ctx)) {
      // Code from zod/compile gives a check no input. An issue sends it back to the
      // parse below, which drops the issue.
      issues.push({ code: "custom", input: value });
      return;
    }
    const given = inputs.get(ctx) as Partial<Record<L | H, unknown>>;
    if (given[low] === undefined) value[low] = value[high];
    else if (given[high] === undefined) value[high] = value[low];
  });
  check._zod.onattach.push((schema) => {
    schema._zod.deferred ??= [];
    schema._zod.deferred.push(() => {
      const run = schema._zod.run.bind(schema._zod);
      schema._zod.run = (payload, ctx) => {
        inputs.set(payload, payload.value);
        return run(payload, ctx);
      };
    });
  });
  return check;
};
