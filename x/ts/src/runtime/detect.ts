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
  if (
    typeof process !== "undefined" &&
    process.versions != null &&
    process.versions.node != null
  )
    return "node";

  if (typeof window === "undefined" || window.document === undefined)
    return "webworker";

  return "browser";
};

export const RUNTIME = detect();

/**
 * Returns true when requests go through the network stack of a browser. That holds in a
 * browser or web worker, and also in an Electron renderer or a jsdom page, which report
 * Node but send with the fetch and WebSocket of the page.
 */
export const usesBrowserNetwork = (): boolean =>
  detect() !== "node" || typeof document !== "undefined";
