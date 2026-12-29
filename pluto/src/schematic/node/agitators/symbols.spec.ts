// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Agitators } from "@/schematic/node/agitators";
import { parseDrawing, sizedOf, specOf } from "@/schematic/testutil";

/** MIXER is the mixer that sits on a line. */
const MIXER = "rotary_mixer";
/** MOUNTED are the agitators that stand on a vessel's nozzle. */
const MOUNTED = Object.keys(Agitators.DEFINITIONS).filter((name) => name !== MIXER);

const pipesOn = (name: string): Map<string, number> =>
  new Map(specOf(name).handles.map((h) => [h.key, 20]));

describe("Agitators", () => {
  it.each(MOUNTED)(
    "should fit the flange that %s stands on to the pipe that holds its mount",
    (name) => {
      const { draw } = sizedOf(name);
      const ring = (...args: Parameters<typeof draw>): string | null =>
        parseDrawing(draw(...args))
          .querySelector(".pluto--solid")!
          .getAttribute("d");
      // A ring stands 3 px out of each wall, with 0.75 px corners.
      expect(ring()).toMatch(/^M-7\.25 /);
      expect(ring(pipesOn(name))).toMatch(/^M-12\.25 /);
      expect(ring(pipesOn(name), 2)).toMatch(/^M-7\.25 /);
    },
  );

  it("should draw the casing of the rotary mixer for the width of its pipe", () => {
    const { markup } = sizedOf(MIXER).draw(pipesOn(MIXER), 2).drawing;
    // At twice the scale, the same stroke leaves 9.25 between wall centers.
    expect(markup).toContain(" 4.63");
    expect(markup).toContain(" -4.62");
  });
});
