// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { describe, expect, it, vi } from "vitest";

import { Custom } from "@/schematic/node/common/custom";

const draw = (): schematic.symbol.Spec =>
  Custom.createBuiltin({ svg: "<svg/>", handles: [] });

describe("Custom.createSpecCache", () => {
  it("should draw once for each key", () => {
    const cached = Custom.createSpecCache();
    const again = vi.fn(draw);
    const first = cached("a", draw);
    expect(cached("a", again)).toBe(first);
    expect(again).not.toHaveBeenCalled();
    expect(cached("b", again)).not.toBe(first);
    expect(again).toHaveBeenCalledOnce();
  });

  it("should drop the drawing that was read longest ago", () => {
    const cached = Custom.createSpecCache();
    const read = cached("read", draw);
    const unread = cached("unread", draw);
    for (let i = 0; i < 31; i++) {
      cached(i.toString(), draw);
      expect(cached("read", draw)).toBe(read);
    }
    expect(cached("unread", draw)).not.toBe(unread);
  });

  it("should share no drawings between two caches", () => {
    const first = Custom.createSpecCache()("a", draw);
    expect(Custom.createSpecCache()("a", draw)).not.toBe(first);
  });
});
