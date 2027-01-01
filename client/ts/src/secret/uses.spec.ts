// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Timeout } from "@synnaxlabs/freighter";
import { uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { AccessDeniedError, NotFoundError } from "@/index";
import type { secret } from "@/secret";
import {
  createFake,
  fakeRefetchTimers,
  movedUsesOf,
  PAST_DEBOUNCE,
} from "@/secret/testutil";

const sorted = (keys: secret.Key[]) => [...keys].sort();

describe("Secret uses after a failed refetch", () => {
  // The change stream stays open, so no reconnect follows the failure.
  it.each([
    ["timed out", new Timeout("the Core answered too late")],
    ["the Core failed", new Error("internal server error")],
  ])("should refetch at the next change a key whose refetch %s", async (_, error) => {
    fakeRefetchTimers();
    const { cachedUses, core, usesRequests, change, watch } = await createFake();
    const [failed, later] = [uuid.create(), uuid.create()];
    await watch(failed, later);
    core.usesOf = movedUsesOf;
    core.failing = (_, uses) => (uses ? error : null);
    change(failed);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests).toEqual([[failed], [later], [failed]]);
    core.failing = null;
    change(later);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests.at(-1)).toEqual(expect.arrayContaining([failed, later]));
    expect(cachedUses(failed)).toEqual(movedUsesOf(failed));
  });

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
    expect(sorted(mustAt(f.usesRequests, n))).toEqual(sorted([a, b, c]));
  });

  it("should refetch the uses of another secret while one secret stays denied", async () => {
    fakeRefetchTimers();
    const { cachedUses, core, usesRequests, change, watch } = await createFake();
    const [revoked, kept] = [uuid.create(), uuid.create()];
    await watch(revoked, kept);
    expect(usesRequests).toEqual([[revoked], [kept]]);
    // A task moves the revoked secret, and the Core sends the change. An admin then
    // takes away retrieve on the secret before the refetch reaches the Core.
    change(revoked);
    core.failing = (keys) =>
      keys.includes(revoked)
        ? new AccessDeniedError(`access to secret ${revoked} denied`)
        : null;
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests).toEqual([[revoked], [kept], [revoked]]);
    // Later, a task moves the other secret, which the subject can still retrieve.
    core.usesOf = movedUsesOf;
    change(kept);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests.slice(3)).toEqual([[kept]]);
    expect(cachedUses(kept)).toEqual(movedUsesOf(kept));
  });
});
