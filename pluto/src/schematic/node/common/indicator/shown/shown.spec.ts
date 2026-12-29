// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { Shown } from "@/schematic/node/common/indicator/shown";

describe("Shown", () => {
  it("should hold a problem of a channel until each symbol that shows it leaves", () => {
    const store = Shown.createStore();
    const first = store.add({ stale: [1, 2], unknown: [] });
    const second = store.add({ stale: [1], unknown: [3] });
    expect(store.has("stale", 1)).toBe(true);
    expect(store.has("unknown", 1)).toBe(false);
    expect(store.has("unknown", 3)).toBe(true);
    first();
    expect(store.has("stale", 1)).toBe(true);
    expect(store.has("stale", 2)).toBe(false);
    second();
    expect(store.has("stale", 1)).toBe(false);
    expect(store.has("unknown", 3)).toBe(false);
  });

  it("should wake a reader once for all the reports of a frame", async () => {
    const store = Shown.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    const symbols = Array.from({ length: 200 }, (_, i) =>
      store.add({ stale: [i + 1], unknown: [] }),
    );
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(1);
    symbols.forEach((leave) => leave());
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(2);
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should not wake a reader that left", async () => {
    const store = Shown.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange)();
    store.add({ stale: [1], unknown: [] });
    await scheduler.nextFrame();
    expect(onChange).not.toHaveBeenCalled();
  });
});
