// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { box, color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { createSynnaxWrapper } from "@/testutil";
import { BandStrip } from "@/vis/bandStrip";
import { bandStrip } from "@/vis/bandStrip/aether";
import { canvasTest } from "@/vis/render/testutil";

const YELLOW = color.construct("#ffff00");
const RED = color.construct("#ff0000");

// The bands cover 0 to 125.
const BANDS: color.Band[] = [
  { key: "high", threshold: 100, color: RED, flashing: false, normal: false },
  { key: "low", threshold: 50, color: YELLOW, flashing: false, normal: false },
];

const renderStrip = async (scale: color.Scale) => {
  const Wrapper = createSynnaxWrapper({
    client: null,
    additionalRegistry: bandStrip.REGISTRY,
    telemFactories: [],
    renderContext: canvasTest.record(),
  });
  const { container } = await renderThemed(
    <Wrapper>
      <div style={{ width: 200, height: 9 }}>
        <BandStrip.BandStrip aetherKey="strip" box={box.ZERO} scale={scale} />
      </div>
    </Wrapper>,
  );
  const strip = container.querySelector<HTMLElement>(".pluto-band-strip");
  if (strip == null) throw new Error("expected a strip");
  const zones = [...strip.querySelectorAll<HTMLElement>(".pluto-band-strip__zone")].map(
    (el) => ({
      left: el.offsetLeft,
      width: el.offsetWidth,
      height: el.offsetHeight,
      image: getComputedStyle(el).backgroundImage,
    }),
  );
  return { strip, zones };
};

describe("BandStrip", () => {
  it("should show a zone from each threshold to the next, lowest first", async () => {
    const { strip, zones } = await renderStrip({ bands: BANDS, smooth: false });
    expect(strip.offsetWidth).toBe(200);
    expect(zones).toMatchObject([
      { left: 80, width: 80, height: 9 },
      { left: 160, width: 40, height: 9 },
    ]);
    expect(zones[0].image).toContain("255, 255, 0");
    expect(zones[1].image).toContain("255, 0, 0");
  });

  it("should start a band under a normal one at the low end", async () => {
    const bands = BANDS.map((band) => ({ ...band, normal: band.key === "high" }));
    const { zones } = await renderStrip({ bands, smooth: false });
    expect(zones).toMatchObject([
      { left: 0, width: 100 },
      { left: 100, width: 100 },
    ]);
  });

  it("should blend each zone into the next on a smooth scale", async () => {
    const { zones } = await renderStrip({ bands: BANDS, smooth: true });
    expect(zones[0].image).toContain("255, 255, 0");
    expect(zones[0].image).toContain("255, 0, 0");
    expect(zones[1].image).not.toContain("255, 255, 0");
  });

  it("should show no zone with no bands", async () => {
    const { zones } = await renderStrip({ bands: [], smooth: false });
    expect(zones).toHaveLength(0);
  });
});
