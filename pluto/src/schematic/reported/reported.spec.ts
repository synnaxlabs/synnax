// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { Reported } from "@/schematic/reported";

type Report = Map<string, { x: number; y: number }>;

const createReport = (x: number): Report => new Map([["8", { x, y: 101 }]]);

describe("Reported.createStore", () => {
  it("should hold what a node reports, and notify when it changes", () => {
    const store = Reported.createStore<Report>();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.set("tank", createReport(132.5));
    store.set("tank", createReport(133));
    expect(store.get()).toEqual(new Map([["tank", createReport(133)]]));
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should keep a report equal to the last one, and notify no one", () => {
    const store = Reported.createStore<Report>();
    store.set("tank", createReport(132.5));
    const before = store.get();
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.set("tank", createReport(132.5));
    expect(store.get()).toBe(before);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should drop the report of a node on delete, and notify once", () => {
    const store = Reported.createStore<Report>();
    store.set("tank", createReport(132.5));
    const onChange = vi.fn();
    store.subscribe(onChange);
    store.delete("tank");
    store.delete("tank");
    expect(store.get().has("tank")).toBe(false);
    expect(onChange).toHaveBeenCalledTimes(1);
  });
});
