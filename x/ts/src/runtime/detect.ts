// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** JavaScript runtime environments. */
export type Runtime = "browser" | "node" | "webworker";

/**
 * Does best effort detection of the runtime environment.
 * @returns The runtime environment.
 */
export const detect = (): Runtime => {
  // A bundler can define a process with no versions, and no globalThis.process.
  if (
    typeof process !== "undefined" &&
    (process.versions as Partial<NodeJS.ProcessVersions> | undefined)?.node != null
  )
    return "node";

  if (
    typeof window === "undefined" ||
    (window as Partial<Window>).document === undefined
  )
    return "webworker";

  return "browser";
};

export const RUNTIME = detect();

/**
 * Returns whether the code sends network requests with Node.js APIs, as in Node.js,
 * Bun, Deno, and the Electron main process. Returns false in a page, because a page
 * sends requests through the browser, even when it also has Node.js APIs, as in an
 * Electron renderer with nodeIntegration or a jsdom test.
 */
export const usesNodeNetwork = (): boolean =>
  detect() === "node" && typeof document === "undefined";
