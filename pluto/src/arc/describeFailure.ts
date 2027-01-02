// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, status } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

const OWN_SUBJECT = /^(?:an? |handle |")/i;

const namesOwnSubject = (e: Error): boolean =>
  PathError.matchExact(e) &&
  (OWN_SUBJECT.test(e.error.message) || e.others.some(namesOwnSubject));

/** The lines of an error, with no path before a text that names its own subject. */
const linesOf = (e: Error): string[] => {
  if (!PathError.matchExact(e)) return [e.message];
  const { path, error, prefix, others } = e;
  const text = OWN_SUBJECT.test(error.message)
    ? error.message
    : `${path.join(".")}: ${error.message}`;
  return [
    prefix.length > 0 ? `${prefix}: ${text}` : text,
    ...others.flatMap((other) => linesOf(other)),
  ];
};

/**
 * Converts the error of a request that changes Arcs or their folders into an error with
 * a text for a toast. A text that names its own subject, such as "an Arc with this name
 * already exists" or `handle "pump" is already used`, loses its path. The name of a
 * file before the path stays.
 */
export const toFailure = (e: unknown): Error => {
  const failure = status.fromException(e, "");
  const message =
    e instanceof Error && namesOwnSubject(e)
      ? strings.startSentence(linesOf(e).join("\n"))
      : failure.description;
  // The error handler of Lyra shows only the message of an error.
  return status.toError({ ...failure, message, description: "" });
};

export interface DescribeFailureOptions {
  /** Leaves an error at a path as it is, so a form can show it on the field. */
  keepPath?: boolean;
}

/** Runs a request and throws its error as {@link toFailure} converts it. */
export const describeFailure = async <T>(
  request: () => Promise<T>,
  { keepPath = false }: DescribeFailureOptions = {},
): Promise<T> => {
  try {
    return await request();
  } catch (e) {
    throw keepPath && PathError.matchExact(e) ? e : toFailure(e);
  }
};
