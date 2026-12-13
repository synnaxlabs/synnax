// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, onTestFinished, vi } from "vitest";

import { framer } from "@/framer";
import { PushStreamer } from "@/testutil";

describe("PushStreamer", () => {
  // A browser runs each fake timer that a spec advances as a real task, so a timer per
  // read makes a spec on fake timers slow enough to time out.
  it("should wait for a push with no timer", async () => {
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stream = new PushStreamer();
    const read = stream.read();
    expect(vi.getTimerCount()).toBe(0);
    const frame = new framer.Frame();
    stream.push(frame);
    expect(await read).toBe(frame);
  });

  it("should end a waiting read when closed", async () => {
    const stream = new PushStreamer();
    const next = stream.next();
    stream.close();
    expect(await next).toEqual({ done: true, value: undefined });
  });

  it("should fail a waiting read when dropped", async () => {
    const stream = new PushStreamer();
    const read = stream.read();
    stream.drop();
    await expect(read).rejects.toThrow("stream dropped");
  });
});
