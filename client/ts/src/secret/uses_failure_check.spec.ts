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

import { createFake, fakeRefetchTimers, PAST_DEBOUNCE } from "@/secret/testutil";

describe("Secret uses refetch after a failure", () => {
  it("should fetch the uses of a failed refetch again at the next change", async () => {
    fakeRefetchTimers();
    const { core, usesRequests, change, watch } = await createFake();
    const [failed, later] = [uuid.create(), uuid.create()];
    await watch(failed, later);
    let failUses = 1;
    core.failing = (_, uses) => {
      if (!uses || failUses === 0) return null;
      failUses--;
      return new Error("internal server error");
    };
    change(failed);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests).toEqual([[failed], [later], [failed]]);
    change(later);
    await vi.advanceTimersByTimeAsync(PAST_DEBOUNCE);
    expect(usesRequests.at(-1)).toEqual(expect.arrayContaining([failed, later]));
  });
});
