// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { geometry } from "@/schematic/geometry";

describe("touches", () => {
  const canvas = box.construct(0, 0, 100, 100);
  it("includes touching edges and lines with zero width", () => {
    expect(geometry.touches(canvas, box.construct(100, 10, 120, 20))).toBe(true);
    expect(geometry.touches(box.construct(5, 0, 5, 80), canvas)).toBe(true);
  });
  it("keeps a fractional gap", () => {
    expect(geometry.touches(canvas, box.construct(100.01, 0, 110, 10))).toBe(false);
  });
});
