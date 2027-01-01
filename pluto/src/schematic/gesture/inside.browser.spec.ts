// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Gesture } from "@/schematic/gesture";

describe("Gesture.inside", () => {
  it("checks the current canvas and rejects missing targets", () => {
    const canvas = document.createElement("div");
    const other = document.createElement("div");
    const child = document.createElement("div");
    const event = new PointerEvent("pointerdown");
    expect(Gesture.inside(canvas, event)).toBe(false);
    canvas.appendChild(child);
    child.dispatchEvent(event);
    expect(Gesture.inside(canvas, event)).toBe(true);
    expect(Gesture.inside(other, event)).toBe(false);
    expect(Gesture.inside(null, event)).toBe(false);
  });
});
