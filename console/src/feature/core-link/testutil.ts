// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource, type status } from "@synnaxlabs/client";

/**
 * Hides the errors and warnings that other spec files leave on the test Core, which
 * every file shares.
 * @param own - The statuses to keep, by key, or by the ID of the owner as a string.
 * Later changes to it count too.
 * @returns a function that shows them again.
 */
export const hideOtherProblems = (own: string[] = []): (() => void) => {
  const real = globalThis.fetch;
  globalThis.fetch = async (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    const res = await real(input, init);
    if (!url.split("?")[0].endsWith("/status/retrieve") || !res.ok) return res;
    const { statuses, ...rest } = (await res.json()) as { statuses?: status.Status[] };
    return new Response(
      JSON.stringify({
        ...rest,
        statuses: statuses?.filter(
          ({ key, owner, variant }) =>
            own.includes(key) ||
            (owner != null && own.includes(resource.idToString(owner))) ||
            (variant !== "error" && variant !== "warning"),
        ),
      }),
      { headers: res.headers },
    );
  };
  return () => {
    globalThis.fetch = real;
  };
};
