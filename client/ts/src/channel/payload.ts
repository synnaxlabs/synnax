// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, math, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { type Key, type Payload, payloadZ } from "@/channel/types.gen";
import { project } from "@/project";
import { util } from "@/util";

/**
 * Zod schema for {@link New}. It refuses a field that the Core sets, and any other
 * field it does not know.
 */
export const newZ = z.strictObject(
  payloadZ.pick({
    handle: true,
    name: true,
    leaseholder: true,
    dataType: true,
    virtual: true,
    concurrency: true,
    group: true,
    description: true,
    project: true,
    unit: true,
  }).shape,
);

/** The properties of a new channel. */
export type New = z.input<typeof newZ>;

/**
 * The handles of a channel's folders from the top, then its own handle, joined by '.'.
 * A channel in no folder has its handle alone, such as `pt_01`.
 */
export type Path = string;

/** A channel as a caller names it: a key, or a path that the Core reads. */
export type Lookup = Key | Path;

/** Zod schema for {@link Lookup}. A string stays a string for the Core to read. */
export const lookupZ = z.union([z.uint32(), z.string()]);

/** One or many channels, each named by key or by path. */
export type PrimitiveParams = Lookup | Lookup[];

/**
 * Zod schema for {@link Params}, resolving every form to an array of lookups. A parse
 * throws a ValidationError for a payload with no key.
 */
export const paramsZ = zod.toArray(
  z.union([lookupZ, payloadZ.transform((p) => util.keyOf("channel", p))]),
);
/** Anything that names one or many channels. */
export type Params = Lookup | Payload | (Lookup | Payload)[];

/** Zod schema for {@link ProjectOptions}. */
export const projectOptionsZ = z.object({
  /**
   * The project to read each path in, by key or by name: from the top of the project
   * and of the Global tier. Without it, a path that several projects hold fails with
   * a MultipleFoundError. A channel key needs no project.
   */
  project: project.lookupZ.optional(),
});

/** Options for a call that takes the paths of channels. */
export interface ProjectOptions extends z.input<typeof projectOptionsZ> {}

const CHAR_REGEX = /[a-zA-Z0-9_]/;

const IDENTIFIER_PATTERN = /^[a-zA-Z_][a-zA-Z0-9_]*$/;

/**
 * Rewrites text into an identifier, a handle that Arc reads without quotes. It replaces
 * every other character with an underscore, and adds one before a leading digit.
 */
export const escapeInvalidName = (name: string, changeEmptyToUnderscore = false) => {
  if (name === "") return changeEmptyToUnderscore ? "_" : "";
  if (IDENTIFIER_PATTERN.test(name)) return name;
  // if it doesn't match, convert non-alphanumeric characters to underscores and prepend
  // an underscore if the first character is a digit
  let result = "";
  for (const char of name)
    if (char.match(CHAR_REGEX)) result += char;
    else result += "_";
  if (result[0].match(/^\d/)) result = `_${result}`;
  return result;
};

/** @returns the text that names the channel to a person: its name, or its handle. */
export const displayName = ({ name, handle }: Pick<Payload, "name" | "handle">) =>
  name === "" ? handle : name;

/**
 * @returns whether the caller can retrieve the calculation that writes the channel. The
 * Core sends the key of the calculation only to such a caller.
 */
export const isCalculationReadable = ({ calculation }: Payload): boolean =>
  calculation != null;

/**
 * @returns the lookup that a property of a record names. JavaScript makes a number
 * property a string, so text that holds only digits and fits a key is a key, and any
 * other text is a path. Outside a record, a string is always a path.
 */
export const recordLookup = (text: string): Lookup => {
  if (!/^\d+$/.test(text)) return text;
  const key = Number(text);
  return key <= math.MAX_UINT32 ? key : text;
};

/** The lowest key that a channel can have: a key holds its Core above 20 bits. */
export const MIN_KEY = 2 ** 20;

/**
 * @returns true when the clock of a series is a calculation's own, which is no channel.
 * Such a clock gives each stamp one sample.
 */
export const isCalculationClock = (clock: number): boolean =>
  clock > 0 && clock < MIN_KEY;

/**
 * @returns the lookup of each channel of params, in order. A payload gives its key.
 * @throws {ValidationError} if a payload has no key.
 */
export const lookups = (params: Params): Lookup[] =>
  array
    .toArray(params)
    .map((p) => (typeof p === "object" ? util.keyOf("channel", p) : p));
