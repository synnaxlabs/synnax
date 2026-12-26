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
import { vi } from "vitest";

// Longer than a part stays bright after it comes to rest.
const REST = TimeSpan.milliseconds(1500);

/** Makes the change, and gives each part that it brings to rest the time to fade. */
export const settleAfter = async (change: () => void): Promise<void> => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
  try {
    await act(async () => {
      change();
      await vi.advanceTimersByTimeAsync(REST.milliseconds);
    });
  } finally {
    vi.useRealTimers();
  }
};
