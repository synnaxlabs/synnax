// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Region } from "@/schematic/node/common/region";

const svg = (attributes: string): string =>
  `<svg xmlns="http://www.w3.org/2000/svg" ${attributes}/>`;

describe("Region.measure", () => {
  it.each([
    ["unitless", 'width="40" height="20"', { width: 40, height: 20 }],
    ["px", 'width="40px" height="20px"', { width: 40, height: 20 }],
    ["pt", 'width="30pt" height="15pt"', { width: 40, height: 20 }],
  ])(
    "should return the %s width and height of an svg with no view box",
    (_, attributes, expected) => {
      expect(Region.measure(svg(attributes))).toEqual(expected);
    },
  );

  it.each([
    ["no size", ""],
    ["a percent size", 'width="100%" height="100%"'],
    ["an em size", 'width="2em" height="2ex"'],
  ])("should return 100 by 100 for an svg with no view box and %s", (_, attributes) => {
    expect(Region.measure(svg(attributes))).toEqual({ width: 100, height: 100 });
  });

  it.each([
    ["only whitespace", " "],
    ["three numbers", "0 0 40"],
    ["text", "none"],
    ["a zero width", "0 0 0 20"],
  ])(
    "should return the width and height of an svg whose view box has %s",
    (_, viewBox) => {
      const attributes = `viewBox="${viewBox}" width="40" height="20"`;
      expect(Region.measure(svg(attributes))).toEqual({ width: 40, height: 20 });
    },
  );
});
