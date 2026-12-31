// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { CDN } from "./cdn.ts";

// Site configs load this file in checks that build no package, so it cannot use the
// breaker of X.
const DELAYS_MS = [1000, 2000, 4000];

export interface RetryOptions {
  fetch: typeof fetch;
  /** Receives a message for each failure that gets a retry. */
  warn: (message: string) => void;
}

/**
 * Wraps fetch so that a download from the CDN gets up to three retries, over seven
 * seconds, when the connection drops, also partway through the body, or the CDN
 * returns a 5xx status. Any other status returns at once, and a request to another
 * origin passes through. The caller gets the result of the last retry.
 */
export const retryDownloads =
  ({ fetch: fetcher, warn }: RetryOptions): typeof fetch =>
  async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    if (new URL(url).origin !== CDN) return await fetcher(input, init);
    for (const delay of DELAYS_MS) {
      let failure: string;
      try {
        const response = await fetcher(input, init);
        // A 304 must have a null body, not an empty one.
        const body = response.body == null ? null : await response.arrayBuffer();
        if (response.status < 500) return new Response(body, response);
        failure = `status ${response.status}`;
      } catch (error) {
        failure = String(error);
      }
      warn(`Download of ${url} failed, trying again: ${failure}`);
      await new Promise((resolve) => setTimeout(resolve, delay));
    }
    return await fetcher(input, init);
  };
