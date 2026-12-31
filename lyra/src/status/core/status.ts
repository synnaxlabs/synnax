// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  errors,
  id,
  narrow,
  type optional,
  primitive,
  strings,
  TimeStamp,
} from "@synnaxlabs/x";
import * as z from "zod";

export const VARIANTS = [
  "success",
  "info",
  "warning",
  "error",
  "loading",
  "disabled",
] as const;
export const variantZ = z.enum(VARIANTS);
export type Variant = z.infer<typeof variantZ>;

interface Base<V extends Variant> {
  key: string;
  /** The name of what the status is about. Empty when it is not about a named thing. */
  name: string;
  variant: V;
  /**
   * What happened, in one short line, such as "Failed to save file" or "Saved file". A
   * status that reports a state names the state instead, such as "Disconnected".
   */
  message: string;
  /**
   * Why it happened and what to do now, in full sentences. Raw error text goes here,
   * never in the message. Empty when the message says enough.
   */
  description: string;
  time: TimeStamp;
}

/** A status carrying optional structured details. */
export type Status<
  Details extends z.ZodType = z.ZodNever,
  V extends Variant = Variant,
> = Base<V> & ([Details] extends [z.ZodNever] ? {} : { details: z.output<Details> });

/** A status before it is stamped with a key, a time, a name, and a description. */
export type Crude<
  Details extends z.ZodType = z.ZodNever,
  V extends Variant = Variant,
> = optional.Optional<Base<V>, "key" | "time" | "name" | "description"> &
  ([Details] extends [z.ZodNever] ? {} : { details: z.output<Details> });

/** Stamps a {@link Crude} status with a fresh key and the current time. */
export const create = <
  Details extends z.ZodType = z.ZodNever,
  V extends Variant = Variant,
>(
  spec: Crude<Details, V>,
): Status<Details, V> =>
  ({
    key: id.create(),
    time: TimeStamp.now(),
    name: "",
    description: "",
    ...spec,
  }) as Status<Details, V>;

/** Details a status built by {@link fromException} carries. */
export const exceptionDetailsZ = z.object({
  stack: z.string(),
  error: z.instanceof(Error),
});

const causeChain = (err: Error): string | undefined => {
  const parts: string[] = [];
  for (const cause of errors.causes(err, 8)) {
    if (!(cause instanceof Error)) break;
    if (cause.message.length > 0) parts.push(cause.message);
  }
  return parts.length === 0 ? undefined : parts.join(": ");
};

/**
 * The text a status built by {@link fromException} leads with: a message, or a message
 * with the name of what the status is about and the start of its description.
 */
export type Heading =
  string | (Pick<Base<Variant>, "message" | "name"> & { description?: string });

/**
 * Turns any thrown value into an error status. The heading sets the message and name,
 * and can start the description. The error's own message and its flattened cause chain
 * end the description as a sentence with a capital, and the details keep the error and
 * its stack.
 */
export const fromException = (
  exc: unknown,
  heading: Heading,
): Status<typeof exceptionDetailsZ, "error"> => {
  const err = errors.fromUnknown(exc);
  const { message, name, description } =
    typeof heading === "string"
      ? { message: heading, name: "", description: undefined }
      : heading;
  const raw = strings.startSentence(
    [err.message, causeChain(err)].filter((p) => p != null).join(": "),
  );
  return create<typeof exceptionDetailsZ, "error">({
    variant: "error",
    name,
    message,
    description: description == null ? raw : `${description} ${raw}`,
    details: { stack: err.stack ?? "", error: err },
  });
};

/** @returns the variant unless it is one of the removed ones. */
export const removeVariants = (
  variant?: Variant,
  remove: Variant | Variant[] = [],
): Variant | undefined => {
  if (variant == null) return undefined;
  if (Array.isArray(remove)) return remove.includes(variant) ? undefined : variant;
  return remove === variant ? undefined : variant;
};

const renderDescription = (description: string): string => {
  if (description.includes("\n")) return `Description:\n${description}`;
  try {
    return `Description:\n${JSON.stringify(JSON.parse(description), null, 2)}`;
  } catch {
    return `Description: ${description}`;
  }
};

/** Renders a status as readable text, pretty-printing a JSON description. */
export const toString = <Details extends z.ZodType = z.ZodNever>(
  stat: Status<Details>,
): string => {
  const parts: string[] = [];
  let header = stat.variant.toUpperCase();
  if (primitive.isNonZero(stat.name)) header += ` [${stat.name}]`;
  parts.push(`${header}: ${stat.message}`);
  if (primitive.isNonZero(stat.description))
    parts.push(renderDescription(stat.description));
  if ("details" in stat && narrow.isObject(stat.details)) {
    const details = stat.details as Record<string, unknown>;
    if (typeof details.stack === "string" && details.stack !== "")
      parts.push(`Stack Trace:\n${details.stack}`);
    const extra = Object.fromEntries(
      Object.entries(details).filter(([k]) => k !== "stack" && k !== "error"),
    );
    if (Object.keys(extra).length > 0)
      parts.push(`Details:\n${JSON.stringify(extra, null, 2)}`);
  }
  return parts.join("\n\n");
};

/**
 * Marks text as code in a status description, so the description shows it as code.
 * Text that holds a backtick or a line break cannot be marked, so it stays plain.
 */
export const inlineCode = (text: string): string =>
  text === "" || /[`\n]/.test(text) ? text : `\`${text}\``;
