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
import { describe, expect, it, vi } from "vitest";

import {
  createFake,
  fakeRefetchTimers,
  movedUsesOf,
  PAST_DEBOUNCE,
} from "@/secret/testutil";
import { expectLive } from "@/testutil";

describe("Secret uses refetch", () => {
  it("should refetch the uses of a change whose refetch timed out", async () => {
    fakeRefetchTimers();
    const { secrets, core, usesRequests, change, watch } = await createFake();
    const [slow, later] = [uuid.create(), uuid.create()];
    await watch(slow, later);
    expect(usesRequests).toEqual([[slow], [later]]);
    // A task moves its secret, and the refetch that the change starts times out. The
    // change stream stays open, so no reconnect follows.
    core.usesOf = movedUsesOf;
    const timeout = new Timeout("the Core answered too late");
    core.failing = (_, uses) => (uses ? timeout : null);
    change(slow);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests).toEqual([[slow], [later], [slow]]);
    core.failing = null;
    change(later);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    const cached = expectLive(
      secrets.watch({ key: slow, includeUses: true }).getCached(),
    );
    expect(cached.uses).toEqual(movedUsesOf(slow));
  });
});
