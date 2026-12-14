// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { Handle } from "@/schematic/node/common/handle";

describe("Handle.createStarts", () => {
  it("should hold the starts a node reports, and notify when they change", () => {
    const starts = Handle.createStarts();
    const onChange = vi.fn();
    starts.subscribe(onChange);
    starts.set("tank", new Map([["8", { x: 132.5, y: 101 }]]));
    expect(starts.get().get("tank")?.get("8")).toEqual({ x: 132.5, y: 101 });
    expect(onChange).toHaveBeenCalledTimes(1);
  });

  it("should not notify when a node reports the starts it already holds", () => {
    const starts = Handle.createStarts();
    starts.set("tank", new Map([["8", { x: 132.5, y: 101 }]]));
    const onChange = vi.fn();
    starts.subscribe(onChange);
    starts.set("tank", new Map([["8", { x: 132.5, y: 101 }]]));
    starts.set("other", new Map());
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should drop the starts of a node on delete", () => {
    const starts = Handle.createStarts();
    starts.set("tank", new Map([["8", { x: 132.5, y: 101 }]]));
    starts.delete("tank");
    expect(starts.get().has("tank")).toBe(false);
  });
});
