// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import { afterEach, beforeEach, vi } from "vitest";

// Longer than a part stays bright after it comes to rest.
const REST = TimeSpan.milliseconds(1500);

/**
 * Fakes the timers of each spec in the describe block from before its render, so
 * {@link settleAfter} also ends a rest that started before it. The timers still move
 * with real time, so a wait for the page works.
 */
export const fakeRest = (): void => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });
  });
  afterEach(() => {
    vi.useRealTimers();
  });
};

/** Makes the change, and gives each part that is at rest the time to fade. */
export const settleAfter = async (change: () => void): Promise<void> => {
  if (!vi.isFakeTimers()) throw new Error("call fakeRest in the describe block");
  await act(async () => {
    change();
    await vi.advanceTimersByTimeAsync(REST.milliseconds);
  });
};
