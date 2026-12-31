// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";

const BASE_WAIT = TimeSpan.seconds(1);
const SCALE = 2;
const MAX_RETRIES = 3;

/**
 * Counts the failed background fetches of one cached answer and paces their retries:
 * 3 retries, after 1 s, 2 s, and 4 s. A fetch that fails while the Core is
 * unreachable is not counted, since the reconcile after the reconnect fetches again.
 */
export class Retries {
  private failures = 0;

  /**
   * Counts a failure.
   * @returns the wait before the next retry, or undefined when the retries ran out.
   * The count then starts again, so the caller reports the failure once.
   */
  fail(): TimeSpan | undefined {
    this.failures++;
    if (this.failures > MAX_RETRIES) {
      this.failures = 0;
      return undefined;
    }
    return BASE_WAIT.mult(SCALE ** (this.failures - 1));
  }

  /** Starts the count again after a fetch succeeds or the answer resets. */
  reset(): void {
    this.failures = 0;
  }
}
