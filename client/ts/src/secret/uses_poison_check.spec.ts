// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { AccessDeniedError } from "@/index";
import {
  createFake,
  fakeRefetchTimers,
  movedUsesOf,
  PAST_DEBOUNCE,
} from "@/secret/testutil";
import { expectLive } from "@/testutil";

describe("Secret uses refetch after a denied refetch", () => {
  it("should refetch the uses of another secret while one secret stays denied", async () => {
    fakeRefetchTimers();
    const { secrets, core, usesRequests, change, watch } = await createFake();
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
    const cached = expectLive(
      secrets.watch({ key: kept, includeUses: true }).getCached(),
    );
    expect(cached.uses).toEqual(movedUsesOf(kept));
  });
});
