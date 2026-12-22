// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { snap } from "@/vis/diagram/snap";
import { canvasTest } from "@/vis/render/testutil";
import { scale } from "@/vis/scale/aether";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });

/** Tile is a stand-in for the canvas of one tile of a dot pattern. */
class Tile {
  readonly size: number;
  readonly transforms: DOMMatrix2DInit[] = [];
  constructor(width: number) {
    this.size = width;
  }
  getContext() {
    return {
      fillStyle: "",
      beginPath: () => {},
      arc: () => {},
      fill: () => {},
      createPattern: () => ({
        tile: this,
        setTransform: (m: DOMMatrix2DInit) => this.transforms.push(m),
      }),
    };
  }
}

interface Grid {
  gap: number;
  opacity: number;
}

const setup = (
  snapState: diagram.GridState["snap"],
  zoom: number,
  children: Record<string, { type: string; state: unknown }> = {},
) => {
  const recorder = canvasTest.record();
  renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry: { ...diagram.REGISTRY, ...scale.REGISTRY },
    children: {
      g: { type: diagram.Grid.TYPE, state: { snap: snapState } },
      ...children,
    },
  }).component.render();
  return recorder;
};

/** grids reads each dot grid the lower canvas fills: its gap and its opacity. */
const grids = (recorder: canvasTest.Recorder, zoom: number): Grid[] => {
  const out: Grid[] = [];
  let opacity = 1;
  let tile: Tile | undefined;
  for (const { op, args } of recorder.lower2d.calls) {
    if (op === "set:globalAlpha") opacity = args[0] as number;
    if (op === "set:fillStyle") tile = (args[0] as { tile?: Tile }).tile;
    if (op !== "fillRect" || tile == null) continue;
    const { a = 1 } = tile.transforms[0];
    out.push({ gap: (tile.size * a) / zoom, opacity });
  }
  return out;
};

describe("diagram grid", () => {
  beforeEach(() => vi.stubGlobal("OffscreenCanvas", Tile));
  afterEach(() => vi.unstubAllGlobals());

  it("should draw one grid at the plain gap in a diagram that does not snap", () => {
    expect(grids(setup("none", 1), 1)).toEqual([{ gap: 20, opacity: 1 }]);
  });

  it.each([2, 0.3])("should draw one grid while snapping is off at %f", (zoom) => {
    expect(grids(setup("disabled", zoom), zoom)).toEqual([
      { gap: expect.closeTo(20), opacity: 1 },
    ]);
  });

  it.each([
    { zoom: 0.3, want: [] },
    { zoom: 0.4, want: [{ gap: snap.MAJOR_GRID, opacity: 1 / 3 }] },
    { zoom: 1, want: [{ gap: snap.MAJOR_GRID, opacity: 1 }] },
    {
      zoom: 1.5,
      want: [
        { gap: snap.MAJOR_GRID, opacity: 1 },
        { gap: snap.GRID, opacity: 0.375 },
      ],
    },
    {
      zoom: 2,
      want: [
        { gap: snap.MAJOR_GRID, opacity: 1 },
        { gap: snap.GRID, opacity: 0.75 },
      ],
    },
  ])(
    "should fade the major dots out below 50% and the snap grid in from 100% to 200% at $zoom",
    ({ zoom, want }) => {
      expect(grids(setup("enabled", zoom), zoom)).toEqual(
        want.map(({ gap, opacity }) => ({
          gap: expect.closeTo(gap),
          opacity: expect.closeTo(opacity),
        })),
      );
    },
  );

  it("should draw under a level that fills a scale", () => {
    const source = telemTest.source<number>(50);
    const recorder = setup("none", 1, {
      s: {
        type: scale.Scale.TYPE,
        state: scale.Scale.z.parse({
          box: box.construct(0, 0, 60, 200),
          telem: telemTest.numberSourceSpec(source),
          color: color.construct("#00ff00"),
        }),
      },
    });
    const ops = recorder.lower2d.calls.map(({ op }) => op);
    const grid = ops.indexOf("fillRect");
    const level = ops.findIndex((op) => op === "rect" || op === "roundRect");
    expect(grid).toBeGreaterThanOrEqual(0);
    expect(level).toBeGreaterThan(grid);
  });
});
