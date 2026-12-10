// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { onTestFinished, vi } from "vitest";

/**
 * Stubs FontFace to record each load of a face until the spec finishes.
 * @returns the loads, in the order they started.
 */
export const recordFontLoads = (): Array<Promise<FontFace>> => {
  const loads: Array<Promise<FontFace>> = [];
  class RecordedFontFace extends FontFace {
    override async load(): Promise<FontFace> {
      const load = super.load();
      loads.push(load);
      return await load;
    }
  }
  vi.stubGlobal("FontFace", RecordedFontFace);
  onTestFinished(() => {
    vi.unstubAllGlobals();
  });
  return loads;
};
