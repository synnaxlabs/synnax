// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming as LyraTheming } from "@synnaxlabs/lyra/theming";
import { box, type direction } from "@synnaxlabs/x";
import { render, screen, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { assert, describe, expect, it } from "vitest";

import type { aether } from "@/aether/aether";
import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { aetherTest, createAsyncSynnaxWrapper } from "@/testutil";
import { text } from "@/text/aether";
import { Theming } from "@/theming";
import { theming } from "@/theming/aether";
import { canvasTest } from "@/vis/render/testutil";

const LABEL = "Temperature (°C)";
const FAMILY = LyraTheming.SYNNAX_LIGHT.typography.family;
// The space that a y axis leaves beside its label, in pixels.
const GAP = 9;
const REGION = box.construct(0, 0, 800, 600);
const LAYOUT: lineplot.YAxisLayoutContext = {
  tracks: {},
  plot: REGION,
  viewport: box.DECIMAL,
  container: REGION,
  hold: false,
  resets: 0,
  open: null,
  yFrame: 0,
  breaksHidden: false,
  openBreaks: [],
  region: REGION,
  canvases: ["lower2d"],
  pointer: null,
  coordinates: new lineplot.Coordinates([{ lower: 0, upper: 1 }], box.DECIMAL),
  held: false,
  wasHeld: false,
};

// The size and the weight of each level that a plot of 0.62 can hold.
const LEVELS: [size: number, weight: number][] = [
  [33, 500],
  [27, 500],
  [21, 500],
  [16, 500],
  [14, 450],
  [13, 400],
  [12, 400],
  [11, 400],
];

const newMeasureContext = (): OffscreenCanvasRenderingContext2D => {
  const ctx = new OffscreenCanvas(1, 1).getContext("2d");
  assert(ctx != null);
  return ctx;
};

interface Look {
  size: number;
  weight: number;
}

// renderLabel renders a y axis with the label under the theme, and returns its worker
// component.
const renderLabel = async (
  Theme: FC<PropsWithChildren>,
  look: Look,
  labelDirection: direction.Direction,
) => {
  const roots: aether.Root[] = [];
  const wrapper = await createAsyncSynnaxWrapper({
    client: null,
    additionalRegistry: lineplot.REGISTRY,
    renderContext: canvasTest.record(newMeasureContext),
    onRoot: (r) => roots.push(r),
  });
  const { unmount } = render(
    <Theme>
      <LinePlot.Frame>
        <LinePlot.YAxis
          axisKey="y1"
          location="left"
          label={LABEL}
          labelStyle={{ type: "fixed", ...look }}
          labelDirection={labelDirection}
        />
      </LinePlot.Frame>
    </Theme>,
    { wrapper },
  );
  await screen.findByText(LABEL);
  const components = roots.flatMap(aetherTest.flatten);
  const axis = components.find((c) => c instanceof lineplot.YAxis);
  // The wrapper mounts a provider with no fonts outside the one of the theme.
  const provider = components.findLast((c) => c instanceof theming.Provider);
  assert(axis != null && provider != null);
  return { axis, provider, unmount };
};

// drawnWidth returns the width of the label on one line of the page. The page and the
// worker have a font set each in production, and share one here. So this render loads
// no font of the worker, and unmounts before another one does.
const drawnWidth = async (look: Look): Promise<number> => {
  const { unmount } = await renderLabel(LyraTheming.Provider, look, "x");
  const label = screen.getByText(LABEL);
  // The frame has no size here, so the label would wrap.
  label.style.whiteSpace = "nowrap";
  const { width } = label.getBoundingClientRect();
  unmount();
  return width;
};

// releasedDimensions returns the size that 0.62 measured for the label: in the font of
// the page, with no weight.
const releasedDimensions = (size: number) =>
  new text.Service(newMeasureContext).dimensions(LABEL, `${size}px ${FAMILY}`);

// labelSpace returns the space that the axis gives its label, in the fonts that the
// worker loads.
const labelSpace = async (
  look: Look,
  labelDirection: direction.Direction,
): Promise<number> => {
  const { axis, provider } = await renderLabel(Theming.Provider, look, labelDirection);
  // The provider gives a copy of its theme once every font is in.
  await waitFor(() => expect(axis.internal.theme).not.toBe(provider.state.theme));
  const sizes = axis.sizes(axis.layout(LAYOUT).axis);
  assert(sizes != null);
  return sizes.label - GAP;
};

describe("LinePlot.YAxis label", () => {
  it.each(LEVELS)(
    "should give a horizontal label the width that the page draws at %i px and %i",
    async (size, weight) => {
      const look = { size, weight };
      const drawn = await drawnWidth(look);
      const space = await labelSpace(look, "x");
      // The measure is the ink of the text in whole pixels, so it is a little less than
      // the width. The gap holds the rest.
      expect(space).toBeLessThanOrEqual(drawn);
      expect(space).toBeGreaterThan(drawn - GAP / 3);
    },
  );

  it.each(LEVELS.filter(([, weight]) => weight === 400))(
    "should give a horizontal label the width that 0.62 gave it at %i px and %i",
    async (size, weight) => {
      const { width } = releasedDimensions(size);
      expect(await labelSpace({ size, weight }, "x")).toBe(width);
    },
  );

  it.each(LEVELS)(
    "should give a rotated label the height that 0.62 gave it at %i px and %i",
    async (size, weight) => {
      const { height } = releasedDimensions(size);
      expect(await labelSpace({ size, weight }, "y")).toBe(height);
    },
  );
});
