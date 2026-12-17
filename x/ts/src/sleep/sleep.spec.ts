// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { sleep } from "@/sleep";
import { TimeSpan } from "@/telem";

describe("sleep", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should read a number as milliseconds", async () => {
    let done = false;
    void sleep.sleep(20).then(() => (done = true));
    await vi.advanceTimersByTimeAsync(19);
    expect(done).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(done).toBe(true);
  });

  it("should wait out a span longer than setTimeout can hold", async () => {
    let done = false;
    void sleep.sleep(TimeSpan.days(30)).then(() => (done = true));
    await vi.advanceTimersByTimeAsync(TimeSpan.days(29).milliseconds);
    expect(done).toBe(false);
    await vi.advanceTimersByTimeAsync(TimeSpan.days(1).milliseconds);
    expect(done).toBe(true);
  });
});
