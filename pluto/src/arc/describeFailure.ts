// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, status } from "@synnaxlabs/client";
import { strings } from "@synnaxlabs/x";

const OWN_SUBJECT = /^(?:an? |")/;

/**
 * Converts the error of a request that changes Arcs or their folders into an error with
 * a text for a toast. The text of a used name, such as "an Arc with this name already
 * exists", names its own subject, so it loses its path.
 */
export const toFailure = (e: unknown): Error => {
  const failure = status.fromException(e, "");
  const message =
    PathError.matchExact(e) && OWN_SUBJECT.test(e.error.message)
      ? strings.startSentence(e.error.message)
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
