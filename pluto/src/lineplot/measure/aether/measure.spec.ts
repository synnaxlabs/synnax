// Copyright 2027 Synnax Labs, Inc.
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

const point = (
  position: xy.XY,
  value: xy.XY,
  names: Partial<Pick<line.FindResult, "units" | "axisLabel">> = {},
): line.FindResult => ({
  key: "line",
  position,
  value,
  color: color.construct("#ff0000"),
  label: "line",
  units: "",
  bounds: { lower: 0, upper: 10 },
  ...names,
});

const texts = (recorder: canvasTest.Recorder): string[] =>
  recorder.overlay2d.calls
    .filter((c) => c.op === "fillText")
    .map((c) => String(c.args[0]));

const arcs = (recorder: canvasTest.Recorder): number =>
  recorder.upper2d.calls.filter((c) => c.op === "arc").length;

// HOVER is a pointer over the plot, near the first point.
const HOVER = { x: 300, y: 150 };

// create mounts a measure with two clicks, on a relative x axis when relative is true.
const create = (relative: boolean, recorder: canvasTest.Recorder): measure.Measure => {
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
  return h.child<measure.Measure>(MEASURE_KEY);
};

const mount = (
  relative: boolean,
  broken = false,
  pointer: xy.XY | null = null,
  recorder: canvasTest.Recorder = canvasTest.record(),
  names: Parameters<typeof point>[2] = {},
  twoNames = names,
) => {
  const m = create(relative, recorder);
  const one = point(
    { x: 0.75, y: 0.75 },
    { x: Number(TimeSpan.seconds(10).valueOf()), y: 0 },
    names,
  );
  const two = point({ x: 0.25, y: 0.25 }, { x: 0, y: 10 }, twoNames);
  canvasTest.frame(m, {
    findByXDecimal: (x) => [x > 0.5 ? one : two],
    findByXValue: (x) => [x > 0 ? one : two],
    closedBetween: () => broken,
    region: REGION,
    canvases: ["upper2d", "overlay2d"],
    pointer,
  });
  const lines = recorder.upper2d.calls.filter((c) => c.op === "lineTo").length;
  return { texts: texts(recorder), lines, recorder };
};

describe("Measure", () => {
  it("should report a negative slope when the second point is left of the first", () => {
    expect(mount(false).texts).toContain("-1");
  });

  it("should draw its labels over the legend, and its points and lines under it", () => {
    const { upper2d, overlay2d } = mount(false).recorder;
    const ops = (canvas: canvasTest.RecordingCanvas) => canvas.calls.map((c) => c.op);
    expect(ops(upper2d)).toEqual(expect.arrayContaining(["lineTo", "arc"]));
    expect(ops(upper2d)).not.toContain("fillText");
    expect(ops(overlay2d)).toContain("fillText");
    expect(ops(overlay2d)).not.toContain("arc");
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
    for (const { label, value } of rows)
      expect(label.x + width(label.text, label.font)).toBeLessThanOrEqual(
        value.x - width(value.text, value.font),
      );
  });

  it("should label a point with its time from zero on a relative axis", () => {
    expect(mount(true).texts).toContain("T+10.000 s");
  });

  it.each([
    { name: "the units of the line", names: { units: "bar", axisLabel: "Pressure" } },
    { name: "the label of the axis with no units", names: { axisLabel: "bar" } },
  ])("should measure in $name", ({ names }) => {
    const { texts } = mount(false, false, null, canvasTest.record(), names);
    expect(texts).toEqual(expect.arrayContaining(["10 bar", "-1 bar / s"]));
  });

  it("should give the difference of two lines in different units no unit", () => {
    const [one, two] = [{ units: "psi" }, { units: "°C" }];
    const { texts } = mount(false, false, null, canvasTest.record(), one, two);
    expect(texts).toEqual(expect.arrayContaining(["10", "-1", "0 psi", "10 °C"]));
  });

  describe("layout", () => {
    it("should lay out the value nearest the pointer, and none with no pointer", () => {
      const m = create(false, canvasTest.record());
      const ctx = {
        findByXDecimal: () => [point({ x: 0.75, y: 0.75 }, { x: 1, y: 0 })],
        findByXValue: () => [],
        closedBetween: () => false,
        region: REGION,
        canvases: ["upper2d" as const],
      };
      expect(m.layout({ ...ctx, pointer: HOVER }).hover?.key).toEqual("line");
      expect(m.layout({ ...ctx, pointer: null }).hover).toBeNull();
    });

    it("should skip a line with no value at the pointer", () => {
      const m = create(false, canvasTest.record());
      // A hidden line, or one with no sample at the pointer, reports no value.
      const missing = { ...point({ x: 0, y: 0 }, { x: NaN, y: NaN }), key: "missing" };
      const found = point({ x: 0.75, y: 0.75 }, { x: 1, y: 0 });
      const ctx = {
        findByXValue: () => [],
        closedBetween: () => false,
        region: REGION,
        canvases: ["upper2d" as const],
        pointer: { x: 10, y: 190 },
      };
      expect(
        m.layout({ ...ctx, findByXDecimal: () => [missing, found] }).hover?.key,
      ).toEqual("line");
      expect(m.layout({ ...ctx, findByXDecimal: () => [missing] }).hover).toBeNull();
    });
  });

  describe("hover", () => {
    it("should circle the point nearest the pointer over the plot", () => {
      expect(arcs(mount(false, false, HOVER).recorder)).toBeGreaterThan(
        arcs(mount(false).recorder),
      );
    });
  });

  it("should show a zero ΔX for two points at the same time", () => {
    const recorder = canvasTest.record();
    const m = create(false, recorder);
    const one = point({ x: 0.75, y: 0.75 }, { x: 0, y: 0 });
    const two = point({ x: 0.75, y: 0.25 }, { x: 0, y: 10 });
    canvasTest.frame(m, {
      findByXDecimal: (x) => [x > 0.5 ? one : two],
      findByXValue: () => [one],
      closedBetween: () => false,
      region: REGION,
      canvases: ["upper2d", "overlay2d"],
      pointer: null,
    });
    const deltaX = canvasTest
      .labeledValues(recorder)
      .find(({ label }) => label.text === "ΔX");
    expect(deltaX?.value.text).toEqual("0s");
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
