// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useSyncExternalStore } from "react";

const REDUCED_MOTION = "(prefers-reduced-motion: reduce)";

const subscribe = (onChange: () => void): (() => void) => {
  const query = matchMedia(REDUCED_MOTION);
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
};

/**
 * Returns true when the visitor accepts motion. It is false on the server, so a graphic
 * is still until its island loads and knows the answer.
 */
export const useMotion = (): boolean =>
  useSyncExternalStore(
    subscribe,
    () => !matchMedia(REDUCED_MOTION).matches,
    () => false,
  );
