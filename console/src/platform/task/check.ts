// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import * as z from "zod";

import { ConfigFieldError } from "@/platform/task/types";

/** Reports an issue at a path in the checked value. A warning never blocks a deploy. */
export interface ReportIssue {
  (path: PropertyKey[], message: string, variant?: "warning"): void;
}

/**
 * A schema that passes every value and reports issues through `report`, for a check
 * that the form runs with `Form.useCheck`.
 */
export const check = <T>(fn: (value: T, report: ReportIssue) => void): z.ZodType<T> =>
  z.custom<T>().check(({ value, issues }) =>
    fn(value, (path, message, variant) =>
      issues.push({
        code: "custom",
        path,
        message,
        input: value,
        params: variant == null ? undefined : { variant },
      }),
    ),
  );

// Of a union, the member with the fewest issues is the one that the value means to be.
const firstError = (issues: z.core.$ZodIssue[]): z.core.$ZodIssue | undefined => {
  const issue = issues.find(
    (i) => i.code !== "custom" || i.params?.variant !== "warning",
  );
  if (issue?.code !== "invalid_union") return issue;
  const [member] = issue.errors
    .filter(({ length }) => length > 0)
    .toSorted((a, b) => a.length - b.length);
  const inner = member == null ? undefined : firstError(member);
  return inner == null ? issue : { ...inner, path: [...issue.path, ...inner.path] };
};

/**
 * Runs a check on a config outside a form, for a deploy that no open form checks.
 * @throws {ConfigFieldError} with the first issue that is not a warning.
 */
export const assertPasses = (schema: z.ZodType, config: unknown): void => {
  const issue = firstError(schema.safeParse(config).error?.issues ?? []);
  if (issue != null)
    throw new ConfigFieldError(issue.path.join(deep.SEPARATOR), issue.message);
};

const accepts = <Z extends z.ZodType>(
  schema: Z,
  config: unknown,
): config is z.infer<Z> => schema.safeParse(config).success;

/**
 * Checks a stored config with the schema of its task type.
 * @returns the config as it is stored, so a field that it leaves out stays out. A parsed
 * copy would get a new key for each channel without one, and no stored channel has it.
 * @throws {ConfigFieldError} with the first issue.
 */
export const checkConfig = <Z extends z.ZodType>(
  schema: Z,
  config: unknown,
): z.infer<Z> => {
  if (accepts(schema, config)) return config;
  assertPasses(schema, config);
  throw new Error("The config of the task is not valid");
};
