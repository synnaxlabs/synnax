// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

// Long enough for its letters to be as frequent as in the text of the sites.
const SAMPLE =
  "Read the samples that a Core stores. A read returns the samples of one or more " +
  "channels in a time range. An operator watches pressures and temperatures during a " +
  "test, opens and closes valves, and compares the results with an earlier run. The " +
  "Console plots live data, and the Driver connects the hardware to it.";

const width = (font: string): number => {
  const context = document.createElement("canvas").getContext("2d");
  if (context == null) throw new Error("no canvas context");
  context.font = font;
  return context.measureText(SAMPLE).width;
};

// A system without Arial keeps its own font, so there is no width to compare.
const installed = async (name: string): Promise<boolean> =>
  await new FontFace("Probe", `local("${name}")`).load().then(
    () => true,
    () => false,
  );

describe("fonts", () => {
  it("should fall back from Inter to the font that stands in for it", () => {
    const names = getComputedStyle(document.body)
      .fontFamily.split(",")
      .map((name) => name.trim().replaceAll('"', ""));
    expect(names).toEqual(["Inter Variable", "Inter Fallback", "sans-serif"]);
  });

  it.for<[number, string]>([
    [350, "Arial"],
    [400, "Arial"],
    [450, "Arial"],
    [500, "Arial"],
    [550, "Arial Bold"],
    [600, "Arial Bold"],
  ])(
    "should keep the width of Inter at weight %i",
    async ([weight, name], { skip }) => {
      skip(!(await installed(name)), `no ${name} on this system`);
      await Promise.all(
        ["Inter Variable", "Inter Fallback"].map((family) =>
          document.fonts.load(`${weight} 100px "${family}"`),
        ),
      );
      const ratio =
        width(`${weight} 100px "Inter Fallback"`) /
        width(`${weight} 100px "Inter Variable"`);
      expect(Math.abs(ratio - 1)).toBeLessThan(0.012);
    },
  );
});
