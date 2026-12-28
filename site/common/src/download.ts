// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { breaker, TimeSpan } from "@synnaxlabs/x";

import { CDN } from "./cdn";

const DEFAULT_RETRY: breaker.Config = {
  baseInterval: TimeSpan.seconds(1),
  maxRetries: 3,
  scale: 2,
};

export interface RetryOptions {
  fetch: typeof fetch;
  /** Receives a message for each failure that gets a retry. */
  warn: (message: string) => void;
  /** Paces the retries of one file. Defaults to three retries over seven seconds. */
  retry?: breaker.Config;
}

/**
 * Wraps fetch so that a download from the CDN gets a retry when the connection drops,
 * also partway through the body, or the CDN returns a 5xx status. Any other status
 * returns at once, and a request to another origin passes through. The caller gets the
 * result of the last retry.
 */
export const retryDownloads =
  ({ fetch: fetcher, warn, retry = DEFAULT_RETRY }: RetryOptions): typeof fetch =>
  async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    if (new URL(url).origin !== CDN) return await fetcher(input, init);
    const retries = new breaker.Breaker(retry);
    while (retries.canRetry) {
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
      await retries.wait();
    }
    return await fetcher(input, init);
  };
