// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { NotFoundError } from "@/index";
import type { secret } from "@/secret";
import { createFake, movedUsesOf } from "@/secret/testutil";

const sorted = (keys: secret.Key[]) => [...keys].sort();

describe("Secret uses after a failed refetch", () => {
  it("should refetch both keys when a change for another key lands during a failed refetch", async () => {
    const f = await createFake();
    const [a, b] = [uuid.create(), uuid.create()];
    await f.watch(a, b);
    const gate = f.gateNext();
    f.change(a);
    await expect.poll(() => gate.reached).toBe(true);
    f.core.usesOf = movedUsesOf;
    f.change(b);
    gate.release(new Error("internal server error"));
    await expect.poll(() => f.cachedUses(b)).toEqual(movedUsesOf(b));
    f.change(b);
    await expect.poll(() => f.cachedUses(a)).toEqual(movedUsesOf(a));
  });

  it("should refetch a key whose change lands again during its failed refetch", async () => {
    const f = await createFake();
    const [a] = [uuid.create()];
    await f.watch(a);
    const gate = f.gateNext();
    f.change(a);
    await expect.poll(() => gate.reached).toBe(true);
    f.core.usesOf = movedUsesOf;
    f.change(a);
    gate.release(new Error("internal server error"));
    await expect.poll(() => f.cachedUses(a)).toEqual(movedUsesOf(a));
  });

  it("should not refetch a key deleted during its failed refetch", async () => {
    const f = await createFake();
    const [a, b] = [uuid.create(), uuid.create()];
    await f.watch(a, b);
    const gate = f.gateNext();
    f.change(a);
    await expect.poll(() => gate.reached).toBe(true);
    f.remove(a);
    await expect.poll(() => f.cachedUses(a)).toBeUndefined();
    gate.release(new Error("internal server error"));
    const n = f.usesRequests.length;
    f.core.usesOf = movedUsesOf;
    f.change(b);
    await expect.poll(() => f.cachedUses(b)).toEqual(movedUsesOf(b));
    expect(f.usesRequests.slice(n).filter((keys) => keys.includes(b))).toEqual([[b]]);
  });

  it("should refetch every key after a reconnect during a failed refetch", async () => {
    const f = await createFake();
    const [a, b] = [uuid.create(), uuid.create()];
    await f.watch(a, b);
    const gate = f.gateNext();
    f.change(a);
    await expect.poll(() => gate.reached).toBe(true);
    f.core.usesOf = movedUsesOf;
    f.drop();
    await expect.poll(() => f.reopened()).toBeGreaterThan(1);
    gate.release(new Error("internal server error"));
    await expect.poll(() => f.cachedUses(a)).toEqual(movedUsesOf(a));
    await expect.poll(() => f.cachedUses(b)).toEqual(movedUsesOf(b));
  });

  it("should keep the survivors of a refetch that finds a deleted key", async () => {
    const f = await createFake();
    const [a, b] = [uuid.create(), uuid.create()];
    await f.watch(a, b);
    f.core.usesOf = movedUsesOf;
    f.core.failing = (keys, uses) =>
      uses && keys.includes(a) ? new NotFoundError(`secret ${a} not found`) : null;
    f.change(a, b);
    await expect.poll(() => f.cachedUses(b)).toEqual(movedUsesOf(b));
    expect(f.errors).toEqual([]);
    const n = f.usesRequests.length;
    f.change(b);
    await expect.poll(() => f.usesRequests.length).toBeGreaterThan(n);
    expect(f.usesRequests.slice(n)).toEqual([[b]]);
  });

  it("should refetch every key of a split refetch whose half fails", async () => {
    const f = await createFake();
    const [a, b, c] = [uuid.create(), uuid.create(), uuid.create()];
    await f.watch(a, b, c);
    f.core.usesOf = movedUsesOf;
    let failB = true;
    f.core.failing = (keys, uses) => {
      if (!uses) return null;
      if (keys.includes(a)) return new NotFoundError(`secret ${a} not found`);
      if (failB && keys.length === 1 && keys[0] === b) return new Error("internal");
      return null;
    };
    f.change(a, b, c);
    await expect.poll(() => f.errors.length).toBeGreaterThan(0);
    failB = false;
    const n = f.usesRequests.length;
    f.change(c);
    await expect.poll(() => f.cachedUses(b)).toEqual(movedUsesOf(b));
    await expect.poll(() => f.cachedUses(c)).toEqual(movedUsesOf(c));
    expect(sorted(f.usesRequests[n])).toEqual(sorted([a, b, c]));
  });
});
