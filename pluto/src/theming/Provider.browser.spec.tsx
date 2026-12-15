// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { render } from "@/testutil";
import { recordFontLoads } from "@/testutil/internal";
import { Theming } from "@/theming";

const WIDTH = 400;
const HEIGHT = 60;

// The total alpha of the ink that the text draws.
const ink = (font: string): number => {
  const ctx = new OffscreenCanvas(WIDTH, HEIGHT).getContext("2d");
  if (ctx == null) throw new Error("no 2d context");
  ctx.font = font;
  ctx.fillStyle = "#000000";
  ctx.fillText("Pressure 14:05:30 Valve OPEN", 4, 40);
  const { data } = ctx.getImageData(0, 0, WIDTH, HEIGHT);
  let total = 0;
  for (let i = 3; i < data.length; i += 4) total += data[i];
  return total;
};

const loaded = (family: string): boolean =>
  Array.from(document.fonts).some(
    (f) => f.family.includes(family) && f.status === "loaded",
  );

describe("Theming.Provider", () => {
  it("should draw each Inter weight heavier than the one below it", async () => {
    const loads = recordFontLoads();
    render(
      <Theming.Provider>
        <div />
      </Theming.Provider>,
      { theming: false },
    );
    const faces: Array<[number, string]> = [
      [700, "Inter Seven"],
      [800, "Inter Eight"],
      [900, "Inter Nine"],
    ];
    // A busy runner can take more than a poll's timeout to load the files.
    await expect.poll(() => loads.length).toBeGreaterThanOrEqual(faces.length);
    await Promise.allSettled(loads);
    await expect.poll(() => faces.every(([, family]) => loaded(family))).toBe(true);
    const inks = faces.map(([weight, family]) => ink(`${weight} 24px ${family}`));
    expect(inks[1]).toBeGreaterThan(inks[0]);
    expect(inks[2]).toBeGreaterThan(inks[1]);
  });
});
