// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { Modals } from "@/platform/modals";

describe("confirmLosses", () => {
  it("should go ahead without a question when nothing is lost", async () => {
    const ask = vi.fn();
    expect(await Modals.confirmLosses(() => [], ask)).toBe(true);
    expect(ask).not.toHaveBeenCalled();
  });

  it("should go ahead when the person confirms", async () => {
    const ask = vi.fn().mockResolvedValueOnce(true);
    expect(await Modals.confirmLosses(() => [{ key: "a" }], ask)).toBe(true);
    expect(ask).toHaveBeenCalledExactlyOnceWith([{ key: "a" }]);
  });

  it.each([false, null])("should stop when the answer is %s", async (answer) => {
    const ask = vi.fn(async () => answer);
    expect(await Modals.confirmLosses(() => ["a"], ask)).toBe(false);
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it.each([true, false])(
    "should ask again about losses that changed, and follow the new answer %s",
    async (answer) => {
      const changed = ["a", "b"];
      let losses = ["a"];
      const ask = vi.fn(async (asked: string[]) => {
        losses = changed;
        return asked.length === 1 || answer;
      });
      expect(await Modals.confirmLosses(() => losses, ask)).toBe(answer);
      expect(ask.mock.calls).toEqual([[["a"]], [changed]]);
    },
  );

  it("should go ahead when the losses go away during the question", async () => {
    let losses = ["a"];
    const ask = vi.fn(async () => {
      losses = [];
      return true;
    });
    expect(await Modals.confirmLosses(() => losses, ask)).toBe(true);
    expect(ask).toHaveBeenCalledTimes(1);
  });

  it("should compare the losses with isSame when it is given", async () => {
    let reads = 0;
    const ask = vi.fn().mockResolvedValueOnce(true);
    const read = () => [{ key: "a", reads: reads++ }];
    const isSame = (a: { key: string }[], b: { key: string }[]) =>
      a[0].key === b[0].key;
    expect(await Modals.confirmLosses(read, ask, isSame)).toBe(true);
    expect(ask).toHaveBeenCalledTimes(1);
  });
});
