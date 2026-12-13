// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { GroupBox } from "@/schematic/node/groupBox";

const TRACE: GroupBox.Trace = {
  size: { width: 100, height: 50 },
  rings: [
    {
      points: [
        { x: 0, y: 25 },
        { x: 50, y: 0 },
        { x: 100, y: 25 },
        { x: 50, y: 50 },
      ],
      halves: [1, 1, 1, 1],
    },
  ],
};

describe("GroupBox.createTraceStore", () => {
  it("should hold the trace reported for each node", () => {
    const store = GroupBox.createTraceStore();
    store.report("c", TRACE);
    expect(store.get().get("c")).toEqual(TRACE);
  });

  it("should notify once for a trace reported twice", () => {
    const store = GroupBox.createTraceStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.report("c", TRACE);
    store.report("c", structuredClone(TRACE));
    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it("should notify when a point or a wall of a ring changes", () => {
    const store = GroupBox.createTraceStore();
    const onChange = vi.fn();
    store.report("c", TRACE);
    store.subscribe(onChange);
    const moved = structuredClone(TRACE);
    moved.rings[0].points[1] = { x: 50, y: 1 };
    store.report("c", moved);
    const thicker = structuredClone(moved);
    thicker.rings[0].halves[2] = 2;
    store.report("c", thicker);
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(store.get().get("c")).toEqual(thicker);
  });

  it("should notify when a trace changes, and when it leaves", () => {
    const store = GroupBox.createTraceStore();
    const onChange = vi.fn();
    store.report("c", TRACE);
    store.subscribe(onChange);
    store.report("c", { ...TRACE, size: { width: 200, height: 50 } });
    store.delete("c");
    store.delete("c");
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(store.get().has("c")).toBe(false);
  });
});
