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

/**
 * Runs a request that changes Arcs or their folders. The Core starts its error text
 * with a lowercase word, so the description of a failure gets a capital. A quoted name
 * at the start keeps its case. An error at a path stays as it is, so a form can show it
 * on the field.
 */
export const describeFailure = async <T>(request: () => Promise<T>): Promise<T> => {
  try {
    return await request();
  } catch (e) {
    let cause = e;
    if (PathError.matchExact(e)) {
      if (e.path[0] !== "requests") throw e;
      // A batch adds the position of the failed request, which tells the user nothing.
      cause = e.error;
    }
    const failure = status.fromException(cause, "");
    const message = strings.startSentence(failure.description);
    // The error handler of Lyra shows only the message of an error.
    throw status.toError({ ...failure, message, description: "" });
  }
};
