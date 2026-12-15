// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { sync } from "@/sync";

describe("Mutex", () => {
  it("should keep the fields of the guard", () => {
    const mu = sync.createMutex({ closed: false });
    expect(mu.closed).toBe(false);
    mu.closed = true;
    expect(mu.closed).toBe(true);
  });

  it("should return the value of the callback", async () => {
    const mu = sync.createMutex({});
    expect(await mu.runExclusive(() => 1)).toBe(1);
    expect(await mu.runExclusive(async () => await Promise.resolve(2))).toBe(2);
  });

  it("should run callbacks one at a time in call order", async () => {
    const mu = sync.createMutex({});
    const order: string[] = [];
    const gate = Promise.withResolvers<void>();
    const first = mu.runExclusive(async () => {
      order.push("first start");
      await gate.promise;
      order.push("first end");
    });
    const second = mu.runExclusive(() => order.push("second"));
    const third = mu.runExclusive(() => order.push("third"));
    await Promise.resolve();
    await Promise.resolve();
    expect(order).toEqual(["first start"]);
    gate.resolve();
    await Promise.all([first, second, third]);
    expect(order).toEqual(["first start", "first end", "second", "third"]);
  });

  it("should release the lock when the callback throws", async () => {
    const mu = sync.createMutex({});
    await expect(
      mu.runExclusive(() => {
        throw new Error("cat");
      }),
    ).rejects.toThrow("cat");
    expect(mu.isLocked()).toBe(false);
    expect(await mu.runExclusive(() => 1)).toBe(1);
  });

  it("should report the lock while a caller holds it", async () => {
    const mu = sync.createMutex({});
    expect(mu.isLocked()).toBe(false);
    const release = await mu.acquire();
    expect(mu.isLocked()).toBe(true);
    release();
    expect(mu.isLocked()).toBe(false);
  });

  it("should ignore a second release", async () => {
    const mu = sync.createMutex({});
    const release = await mu.acquire();
    release();
    const held = await mu.acquire();
    const waiting = mu.acquire();
    release();
    expect(mu.isLocked()).toBe(true);
    held();
    (await waiting)();
    expect(mu.isLocked()).toBe(false);
  });
});
