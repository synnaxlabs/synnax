// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Series } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { framer } from "@/framer";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

interface Rec {
  key: string;
  uses?: unknown[];
}

type Request = { keys: string[]; includeUses?: boolean };

describe("Uses", () => {
  it("should keep the uses of the last change when an earlier refetch replies late", async () => {
    // The refetch throttle runs on fake time, so the spec sets the gaps between changes.
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream });
    let usesOfA: string[] = [];
    let calls = 0;
    let release: () => void = () => {};
    const held = new Promise<void>((resolve) => {
      release = resolve;
    });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve: async ({ keys }: Request): Promise<Rec[]> => {
        calls++;
        const read = usesOfA;
        // The first refetch after a change replies only once the spec releases it.
        if (calls === 2) await held;
        return keys.map((key) => ({ key, uses: key === "a" ? read : [] }));
      },
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(100);
    const change = async (wait: number): Promise<void> => {
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(["recs:a"]),
        }),
      );
      await vi.advanceTimersByTimeAsync(wait);
    };
    usesOfA = ["x"];
    await change(150);
    usesOfA = ["x", "y"];
    await change(300);
    release();
    await vi.advanceTimersByTimeAsync(300);
    expect(calls).toBe(3);
    expect(uses.usesOf("a")).toEqual(["x", "y"]);
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });
});
