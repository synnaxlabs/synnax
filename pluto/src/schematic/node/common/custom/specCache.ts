// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

/** KEPT is how many drawings a symbol keeps. */
const KEPT = 32;

/** SpecCache returns the drawing kept under key, or keeps the one that draw returns. */
export type SpecCache = (
  key: string,
  draw: () => schematic.symbol.Spec,
) => schematic.symbol.Spec;

/**
 * createSpecCache returns a cache of one symbol's drawings, so equal inputs return the
 * same spec. A resize draws at each scale it passes, so the drawing that was read
 * longest ago gives way.
 */
export const createSpecCache = (): SpecCache => {
  const kept = new Map<string, schematic.symbol.Spec>();
  return (key, draw) => {
    const spec = kept.get(key) ?? draw();
    kept.delete(key);
    kept.set(key, spec);
    if (kept.size > KEPT) {
      const [oldest] = kept.keys();
      kept.delete(oldest);
    }
    return spec;
  };
};
