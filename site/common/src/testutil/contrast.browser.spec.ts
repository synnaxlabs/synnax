// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { blend, contrast } from "./contrast";

describe("contrast", () => {
  it("should give the WCAG ratio in either order", () => {
    expect(contrast("rgb(0, 0, 0)", "rgb(255, 255, 255)")).toBeCloseTo(21);
    expect(contrast("rgb(255, 255, 255)", "rgb(0, 0, 0)")).toBeCloseTo(21);
  });
});

describe("blend", () => {
  it("should give the opaque color on top as it is", () => {
    expect(blend("rgb(0, 0, 0)", "rgb(10, 20, 30)")).toBe("rgb(10, 20, 30)");
  });

  it("should mix a translucent color with the one under it", () => {
    expect(blend("rgb(0, 0, 0)", "rgba(255, 255, 255, 0.2)")).toBe("rgb(51, 51, 51)");
  });
});
