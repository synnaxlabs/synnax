// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError } from "@synnaxlabs/client";
import { errors, type state, strings } from "@synnaxlabs/x";

import type { Result } from "@/flux/result";

/** Base for every error Flux raises. Match on it to catch them all. */
export class FluxError extends errors.createTyped("flux") {}

const Base = FluxError.sub("deleted");

const OWN_SUBJECT = /^(a|an|the) /;

/**
 * Builds the sentence that a field shows for a value that the Core refused. Most
 * messages say something about the field: "must be an IP address" on `localAddress`
 * gives "Local address must be an IP address". A message that starts with an article
 * has its own subject, so "a channel named x already exists" stands alone.
 * @param field - The key of the field.
 * @param message - The message of the Core, without its path.
 */
export const refusalText = (field: string, message: string): string =>
  OWN_SUBJECT.test(message)
    ? strings.capitalize(message)
    : `${strings.toSentence(field)} ${message}`;

const nameOf = (corpse: unknown): string | undefined => {
  if (typeof corpse !== "object" || corpse === null || !("name" in corpse))
    return undefined;
  const { name } = corpse;
  return typeof name === "string" ? name : undefined;
};

/** The remains of a deleted record, read in place of the record itself. */
export interface Tombstone {
  /** The deleted record's name, absent when the corpse carried none. */
  name?: string;
}

/** Builds the tombstone a caller renders for the given corpse. */
export const tombstoneOf = (corpse: unknown): Tombstone => ({ name: nameOf(corpse) });

/**
 * Thrown to the error boundary when a query's cached answer is a deletion. The
 * corpse itself stays in the client's cache, typed; only the deleted record's
 * name travels with the error, for display.
 */
export class DeletedError extends Base {
  /** The deleted record's name, absent when the corpse carried none. */
  readonly corpseName?: string;

  constructor(message: string, corpse: unknown) {
    super(message);
    this.corpseName = nameOf(corpse);
  }

  static override readonly matches = (e: unknown): e is DeletedError => Base.matches(e);
}

/**
 * @returns true when the result of a query for one record says that the Core holds no
 * such record. A record that the user cannot read is not deleted.
 */
export const isDeleted = (res: Result<state.State>): boolean => {
  if (res.variant !== "error") return false;
  const { error } = res.status.details;
  return NotFoundError.matches(error.cause) || DeletedError.matches(error);
};
