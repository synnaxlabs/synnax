// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeSpan, type xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { measure } from "@/lineplot/measure/aether";
import { renderAether } from "@/testutil/internal";
import type { line } from "@/vis/line/aether";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const REGION = box.construct(0, 0, 400, 200);
const MEASURE_KEY = "measure";

class Requestor extends aether.Composite<typeof Requestor.stateZ> {
  static readonly TYPE = "measure-test-requestor";
  static readonly stateZ = z.object({});
  override schema = Requestor.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.control(ctx, () => {});
  }
}

const point = (position: xy.XY, value: xy.XY): line.FindResult => ({
  key: "line",
  position,
  value,
  color: color.construct("#ff0000"),
  label: "line",
  bounds: { lower: 0, upper: 10 },
});

const texts = (recorder: canvasTest.Recorder): string[] =>
  recorder.upper2d.calls
    .filter((c) => c.op === "fillText")
    .map((c) => String(c.args[0]));

const arcs = (recorder: canvasTest.Recorder): number =>
  recorder.upper2d.calls.filter((c) => c.op === "arc").length;

// The pointer over the measure, over another component, or off the canvas.
type Pointer = "measure" | "other" | null;

const mount = (
  relative: boolean,
  broken = false,
  pointer: Pointer = null,
  recorder: canvasTest.Recorder = canvasTest.record(),
) => {
  const h = renderAether(Requestor, {
    state: {},
    theming: { theme: theme.themeZ.parse(theme.SYNNAX_DARK), fontURLs: [] },
    render: recorder,
    registry: { [measure.Measure.TYPE]: measure.Measure },
    children: {
      [MEASURE_KEY]: {
        type: measure.Measure.TYPE,
        state: {
          one: { x: 300, y: 150 },
          two: { x: 100, y: 50 },
          relative,
        },
      },
    },
  });
  if (pointer === "measure") h.point({ x: 300, y: 150 });
  else if (pointer === "other")
    h.providers.render?.pointer.set({
      position: { x: 300, y: 150 },
      target: ["other"],
    });
  const one = point(
    { x: 0.75, y: 0.75 },
    { x: Number(TimeSpan.seconds(10).valueOf()), y: 0 },
  );
  const two = point({ x: 0.25, y: 0.25 }, { x: 0, y: 10 });
  h.child<measure.Measure>(MEASURE_KEY).render({
    findByXDecimal: (x) => [x > 0.5 ? one : two],
    findByXValue: (x) => [x > 0 ? one : two],
    closedBetween: () => broken,
    region: REGION,
  });
  const lines = recorder.upper2d.calls.filter((c) => c.op === "lineTo").length;
  return { texts: texts(recorder), lines, recorder };
};

describe("Measure", () => {
  it("should report a negative slope when the second point is left of the first", () => {
    expect(mount(false).texts).toContain("-1");
  });

  it("should draw values with tabular digits", () => {
    expect(canvasTest.fontOf(mount(false).recorder, "-1")).toContain("Inter Tabular");
  });

  it("should keep each label clear of its value whatever width the font gives", () => {
    // Digits measure much wider than letters, as no single width a character can hold.
    const width = (value: string, font: string): number =>
      value.length * (font.includes("Tabular") ? 20 : 8);
    const recorder = canvasTest.record();
    vi.spyOn(recorder.text, "width").mockImplementation(width);
    mount(false, false, null, recorder);
    const rows = canvasTest.labeledValues(recorder);
    expect(rows.map(({ label }) => label.text)).toEqual(
      expect.arrayContaining(["ΔX", "ΔY", "Slope", "X", "Y"]),
    );
    rows.forEach(({ label, value }) =>
      expect(label.x + width(label.text, label.font)).toBeLessThanOrEqual(
        value.x - width(value.text, value.font),
      ),
    );
  });

  it("should label a point with its time from zero on a relative axis", () => {
    expect(mount(true).texts).toContain("T+10.000 s");
  });

  describe("hover", () => {
    it("should circle the point nearest the pointer over the plot", () => {
      expect(arcs(mount(false, false, "measure").recorder)).toBeGreaterThan(
        arcs(mount(false).recorder),
      );
    });

    it("should circle no point for a pointer over another component", () => {
      expect(arcs(mount(false, false, "other").recorder)).toBe(
        arcs(mount(false).recorder),
      );
    });
  });

  describe("across a closed break", () => {
    it("should mark the ΔX and show no slope", () => {
      const { texts: t } = mount(false, true);
      expect(t).toContain("10s //");
      expect(t).not.toContain("Slope");
      expect(t).toContain("ΔY");
    });

    it("should draw no oblique line", () => {
      expect(mount(false, true).lines).toBe(mount(false).lines - 1);
    });
  });
});
