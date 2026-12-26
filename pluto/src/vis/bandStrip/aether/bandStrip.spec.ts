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
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { bandStrip } from "@/vis/bandStrip/aether";
import { diagram } from "@/vis/diagram/aether";
import { fade } from "@/vis/fade/aether";
import { canvasTest } from "@/vis/render/testutil";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const { gray } = THEME.colors;
const TRACK = box.construct({ x: 10, y: 20 }, { width: 100, height: 9 });
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });
const YELLOW = color.construct("#ffff00");
const RED = color.construct("#ff0000");
// The bands cover 0 to 125.
const SCALE: color.Scale = {
  bands: [
    { key: "high", threshold: 100, color: RED, flashing: true, normal: false },
    { key: "low", threshold: 50, color: YELLOW, flashing: false, normal: false },
  ],
  smooth: false,
};

const setup = (
  initial: number,
  state: Partial<z.input<typeof bandStrip.stateZ>> = {},
) => {
  const source = telemTest.source<number>(initial);
  const clock = telemTest.source<number>(0);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry: bandStrip.REGISTRY,
    children: {
      s: {
        type: bandStrip.BandStrip.TYPE,
        state: bandStrip.stateZ.parse({
          box: TRACK,
          source: telemTest.numberSourceSpec(source),
          clock: telemTest.numberSourceSpec(clock),
          scale: SCALE,
          ...state,
        }),
      },
    },
  });
  // Draws one frame, and returns the fill it paints.
  const draw = (): { rect: number[]; color: string } | null => {
    recorder.clear();
    h.component.render();
    const calls = recorder.upper2d.calls;
    const rect = calls.find(({ op }) => op === "fillRect");
    if (rect == null) return null;
    const style = calls.findLast(({ op }) => op === "set:fillStyle");
    return { rect: rect.args as number[], color: style?.args[0] as string };
  };
  return { source, clock, recorder, draw, strip: h.child<bandStrip.BandStrip>("s") };
};

describe("BandStrip", () => {
  it.each<[number, number, color.Color]>([
    [25, 20, gray.l9],
    [50, 40, YELLOW],
    [75, 60, YELLOW],
    [100, 80, RED],
    [500, 100, RED],
  ])("should fill to %d in the color of its band", (value, width, expected) => {
    const { draw } = setup(value);
    const drawn = draw();
    expect(drawn?.rect[0]).toBe(10);
    expect(drawn?.rect[1]).toBe(20);
    expect(drawn?.rect[2]).toBeCloseTo(width);
    expect(drawn?.rect[3]).toBe(9);
    expect(drawn?.color).toBe(color.hex(expected));
  });

  it.each<[string, number, Partial<z.input<typeof bandStrip.stateZ>>]>([
    ["with no sample", NaN, {}],
    ["at the start of the track, below every band", 0, {}],
    ["before its track is measured", 75, { box: box.ZERO }],
  ])("should paint nothing %s", (_, value, state) => {
    expect(setup(value, state).draw()).toBeNull();
  });

  it("should show a sliver of a band that starts at the start of the track", () => {
    const bands = [{ key: "a", threshold: 0, color: RED }];
    const drawn = setup(0, { scale: { bands } }).draw();
    expect(drawn?.rect[2]).toBeCloseTo(4);
    expect(drawn?.color).toBe(color.hex(RED));
  });

  it("should fill in gray in a band with no color", () => {
    const bands = [{ key: "a", threshold: 50, color: color.TRANSPARENT }];
    expect(setup(75, { scale: { bands } }).draw()?.color).toBe(color.hex(gray.l9));
  });

  it("should blend the colors of a smooth scale", () => {
    const drawn = setup(75, { scale: { ...SCALE, smooth: true } }).draw();
    expect(drawn?.color).toBe(color.hex([255, 128, 0, 255]));
  });

  it("should follow its source", () => {
    const { source, recorder, draw } = setup(75);
    recorder.clear();
    source.setValue(100);
    expect(recorder.loopCalls).toHaveLength(1);
    expect(draw()?.color).toBe(color.hex(RED));
  });

  describe("offNominal", () => {
    const band = (props: Partial<z.input<typeof color.bandZ>> = {}) => ({
      scale: { bands: [{ key: "a", threshold: 50, color: RED, ...props }] },
    });

    it.each<[string, number, Partial<z.input<typeof color.bandZ>>, boolean]>([
      ["in a band with a color", 75, {}, true],
      ["below every band", 25, {}, false],
      ["in a normal band", 75, { normal: true }, false],
      ["in a band with no color", 75, { color: color.TRANSPARENT }, false],
      ["with no sample", NaN, {}, false],
    ])("should tell whether a value is off nominal %s", (_, value, props, expected) => {
      const { strip, draw } = setup(value, band(props));
      draw();
      expect(strip.state.offNominal).toBe(expected);
    });

    it("should follow its source", () => {
      const { strip, source } = setup(25);
      source.setValue(75);
      expect(strip.state.offNominal).toBe(true);
      source.setValue(25);
      expect(strip.state.offNominal).toBe(false);
    });
  });

  it("should draw a faded fill weaker and less saturated", () => {
    const { recorder, draw } = setup(100, { faded: true });
    expect(draw()?.color).toBe(color.hex(color.saturate(RED, fade.SATURATION)));
    const alpha = recorder.upper2d.calls.find(({ op }) => op === "set:globalAlpha");
    expect(alpha?.args[0]).toBe(fade.STRENGTH);
  });

  describe("flash", () => {
    it("should dim the fill of a flashing band on each odd tick", () => {
      const { clock, draw } = setup(110);
      const full = draw();
      expect(full?.color).toBe(color.hex(RED));
      clock.setValue(1);
      const low = draw();
      expect(low?.color).toBe(color.hex(color.over(RED, gray.l1, 0.25)));
      expect(low?.rect).toEqual(full?.rect);
      clock.setValue(2);
      expect(draw()?.color).toBe(color.hex(RED));
    });

    it("should dim and fade a translucent band from its own strength", () => {
      const translucent = color.setOpacity(RED, 0.5);
      const bands = [
        { key: "a", threshold: 50, color: translucent, flashing: true, normal: false },
      ];
      const { clock, draw } = setup(75, { scale: { bands } });
      expect(draw()?.color).toBe(color.hex(translucent));
      const strength = color.opacity(translucent);
      clock.setValue(1);
      expect(draw()?.color).toBe(
        color.hex(color.over(RED, gray.l1, strength * bandStrip.FLASH_OPACITY)),
      );
      const { strip, draw: drawStale } = setup(75, { scale: { bands } });
      strip.setState((p) => ({ ...p, stale: true }));
      expect(drawStale()?.color).toBe(
        color.hex(color.over(RED, gray.l1, strength * 0.4)),
      );
    });

    it("should ask for a frame on a tick only while its band flashes", () => {
      const { source, clock, recorder } = setup(75);
      recorder.clear();
      clock.setValue(1);
      expect(recorder.loopCalls).toHaveLength(0);
      source.setValue(110);
      recorder.clear();
      clock.setValue(2);
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should hold still and fade while stale", () => {
      const { clock, recorder, draw, strip } = setup(110);
      strip.setState((p) => ({ ...p, stale: true }));
      const faded = color.hex(color.over(RED, gray.l1, 0.4));
      expect(draw()?.color).toBe(faded);
      recorder.clear();
      clock.setValue(1);
      expect(recorder.loopCalls).toHaveLength(0);
      expect(draw()?.color).toBe(faded);
    });
  });
});
