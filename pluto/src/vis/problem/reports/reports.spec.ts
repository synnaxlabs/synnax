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

import { Reports } from "@/vis/problem/reports";

const report = (props: Partial<Reports.Report> = {}): Reports.Report => ({
  name: "PT-101",
  stale: [],
  missing: [],
  unmatched: [],
  unreadable: [],
  deleted: false,
  ...props,
});

describe("Reports", () => {
  it("should hold a problem of a channel until each part that shows it leaves", () => {
    const store = Reports.createStore();
    const first = store.report("a", report({ stale: [1, 2] }));
    const second = store.report("b", report({ stale: [1], missing: [3] }));
    expect(store.has("stale", 1)).toBe(true);
    expect(store.has("missing", 1)).toBe(false);
    expect(store.has("missing", 3)).toBe(true);
    first();
    expect(store.has("stale", 1)).toBe(true);
    expect(store.has("stale", 2)).toBe(false);
    second();
    expect(store.has("stale", 1)).toBe(false);
    expect(store.has("missing", 3)).toBe(false);
  });

  it("should hold the report of a part with no name, but not as shown", () => {
    const store = Reports.createStore();
    const unnamed = report({ name: "", stale: [1] });
    const leave = store.report("a", unnamed);
    expect(store.has("stale", 1)).toBe(false);
    expect(store.all().get("a")).toBe(unnamed);
    leave();
    expect(store.all().size).toBe(0);
  });

  it("should keep a newer report when an older one of the part leaves", () => {
    const store = Reports.createStore();
    const leave = store.report("a", report({ stale: [1] }));
    const newer = report({ stale: [2] });
    store.report("a", newer);
    leave();
    expect(store.all().get("a")).toBe(newer);
    expect(store.has("stale", 1)).toBe(false);
    expect(store.has("stale", 2)).toBe(true);
  });

  it("should show an older report of the part again when the newer one leaves", () => {
    const store = Reports.createStore();
    const older = report({ stale: [1] });
    store.report("a", older);
    const leave = store.report("a", report({ stale: [2] }));
    leave();
    expect(store.all().get("a")).toBe(older);
    expect(store.has("stale", 1)).toBe(true);
    expect(store.has("stale", 2)).toBe(false);
  });

  it("should hold one report for each of its parts until they leave together", () => {
    const store = Reports.createStore();
    const shared = report({ stale: [1] });
    const other = store.report("c", report({ stale: [1] }));
    const leave = store.report(["a", "b"], shared);
    expect([...store.all().keys()].sort()).toEqual(["a", "b", "c"]);
    expect(store.all().get("b")).toBe(shared);
    other();
    expect(store.has("stale", 1)).toBe(true);
    leave();
    leave();
    expect(store.has("stale", 1)).toBe(false);
    expect(store.all().size).toBe(0);
  });

  it("should not tell a reader of a report for no part", async () => {
    const store = Reports.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.report([], report({ stale: [1] }))();
    await scheduler.nextFrame();
    expect(store.has("stale", 1)).toBe(false);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should give the same reports until a change, and leave the old ones alone", () => {
    const store = Reports.createStore();
    store.report("a", report());
    const before = store.all();
    expect(store.all()).toBe(before);
    store.report("b", report());
    expect(before.size).toBe(1);
    expect(store.all().size).toBe(2);
  });

  it("should wake a reader once for all the reports of a frame", async () => {
    const store = Reports.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    const parts = Array.from({ length: 200 }, (_, i) =>
      store.report(String(i), report({ stale: [i + 1] })),
    );
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(1);
    parts.forEach((leave) => leave());
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(2);
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should not wake a reader that left", async () => {
    const store = Reports.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange)();
    store.report("a", report({ stale: [1] }));
    await scheduler.nextFrame();
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should wait until the last wait ends, and wake its readers once then", async () => {
    const store = Reports.createStore();
    const onChange = vi.fn();
    store.subscribe(onChange);
    expect(store.isWaiting()).toBe(false);
    const [first, second] = [store.wait(), store.wait()];
    first();
    first();
    expect(store.isWaiting()).toBe(true);
    await scheduler.nextFrame();
    expect(onChange).not.toHaveBeenCalled();
    second();
    expect(store.isWaiting()).toBe(false);
    await scheduler.nextFrame();
    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it("should tell a new focus at once, and to no reader of the reports", async () => {
    const store = Reports.createStore();
    const [onReport, onFocus] = [vi.fn(), vi.fn()];
    store.subscribe(onReport);
    store.subscribeFocus(onFocus);
    const parts = new Set(["a"]);
    store.setFocus(parts);
    store.setFocus(parts);
    expect(store.getFocus()).toBe(parts);
    expect(onFocus).toHaveBeenCalledTimes(1);
    await scheduler.nextFrame();
    expect(onReport).not.toHaveBeenCalled();
  });
});
