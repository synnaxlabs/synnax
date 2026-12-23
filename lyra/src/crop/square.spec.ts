// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Crop } from "@/crop";

describe("center", () => {
  it("should take the largest square from the middle of a wide image", () => {
    expect(Crop.center({ width: 600, height: 200 })).toEqual({
      x: 200,
      y: 0,
      side: 200,
    });
  });

  it("should take the largest square from the middle of a tall image", () => {
    expect(Crop.center({ width: 200, height: 600 })).toEqual({
      x: 0,
      y: 200,
      side: 200,
    });
  });
});

describe("rotate", () => {
  it("should follow a corner of the image through a quarter turn", () => {
    const image = { width: 600, height: 200 };
    // The upper left corner goes to the upper right corner of the turned image.
    expect(Crop.rotate(image, { x: 0, y: 0, side: 50 })).toEqual({
      x: 150,
      y: 0,
      side: 50,
    });
  });

  it("should come back to the same square after four turns", () => {
    const square = { x: 40, y: 10, side: 120 };
    let image = { width: 600, height: 200 };
    let turned = square;
    for (let i = 0; i < 4; i++) {
      turned = Crop.rotate(image, turned);
      image = { width: image.height, height: image.width };
    }
    expect(turned).toEqual(square);
  });
});
