// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color as xcolor } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { color } from "@/color";

describe("color.toRef", () => {
  it("should keep a reference as it is", () => {
    const ref: color.Ref = {
      type: "named",
      key: "5c1e7a0b-2d3f-4e6a-8b9c-0d1e2f3a4b5c",
    };
    expect(color.toRef(ref)).toBe(ref);
  });
  it("should make a hex color a fixed color", () => {
    expect(color.toRef("#ff0000")).toEqual({
      type: "fixed",
      value: xcolor.construct("#ff0000"),
    });
  });
  it("should make an RGBA color a fixed color", () => {
    expect(color.toRef([0, 255, 0, 1])).toEqual({
      type: "fixed",
      value: xcolor.construct([0, 255, 0, 1]),
    });
  });
  it("should throw on a color that is not valid", () => {
    expect(() => color.toRef("not a color")).toThrow();
  });
});
