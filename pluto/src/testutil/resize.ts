// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, vi } from "vitest";

/**
 * Replaces ResizeObserver with one that never fires on its own, for each spec of the
 * calling describe block.
 * @returns the callback of each observer made, for a spec to run as a resize.
 */
export const stubResizeObserver = (): (() => void)[] => {
  const resizes: (() => void)[] = [];
  const Base = globalThis.ResizeObserver;
  beforeEach(() => {
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          resizes.push(cb);
        }

        observe(): void {}
        disconnect(): void {}
      },
    );
  });
  afterEach(() => {
    resizes.length = 0;
    vi.stubGlobal("ResizeObserver", Base);
  });
  return resizes;
};
