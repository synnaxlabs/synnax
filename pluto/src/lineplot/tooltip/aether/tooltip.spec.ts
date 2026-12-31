// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeSpan, TimeStamp, type xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { tooltip } from "@/lineplot/tooltip/aether";
import { renderAether } from "@/testutil/internal";
import { theming } from "@/theming/aether";
import type { line } from "@/vis/line/aether";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const DARK = theme.themeZ.parse(theme.SYNNAX_DARK);
const LIGHT = theme.themeZ.parse(theme.SYNNAX_LIGHT);
const REGION = box.construct(0, 0, 400, 200);
const TOOLTIP_KEY = "tooltip";

/** Supplies the render requestor the tooltip reads, which production gets from the
 * plot. The test drives each frame itself. */
class Requestor extends aether.Composite<typeof Requestor.stateZ> {
  static readonly TYPE = "tooltip-test-requestor";
  static readonly stateZ = z.object({});
  override schema = Requestor.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.control(ctx, () => {});
  }
}

const FOUND: line.DrawnFindResult = {
  key: "line",
  position: { x: 0.5, y: 0.5 },
  value: { x: 1, y: 2 },
  color: color.construct("#ff0000"),
  label: "line",
  units: "",
  bounds: { lower: 0, upper: 4 },
  near: true,
};

const strokeStyles = (recorder: canvasTest.Recorder): string[] =>
  recorder.upper2d.calls
    .filter((c) => c.op === "set:strokeStyle")
    .map((c) => String(c.args[0]));

const texts = (recorder: canvasTest.Recorder): string[] =>
  recorder.upper2d.calls
    .filter((c) => c.op === "fillText")
    .map((c) => String(c.args[0]));

const arcs = (recorder: canvasTest.Recorder): number =>
  recorder.upper2d.calls.filter((c) => c.op === "arc").length;

// ruleXs is the x of each vertical line drawn.
const ruleXs = (recorder: canvasTest.Recorder): number[] =>
  recorder.upper2d.calls.filter((c) => c.op === "moveTo").map((c) => Number(c.args[0]));

const CURSOR = { x: 200, y: 100 };

// frame draws one frame of t with the pointer at pointer.
const frame = (
  t: tooltip.Tooltip,
  props: Omit<tooltip.LayoutContext, "canvases" | "pointer">,
  pointer: xy.XY | null = CURSOR,
): void => {
  canvasTest.frame(t, { ...props, canvases: ["upper2d"], pointer });
};

const mount = (
  state: Partial<z.input<typeof tooltip.tooltipStateZ>> = {},
): {
  recorder: canvasTest.Recorder;
  component: tooltip.Tooltip;
} => {
  const recorder = canvasTest.record();
  const h = renderAether(Requestor, {
    state: {},
    theming: { theme: DARK, fontURLs: [] },
    render: recorder,
    registry: { [tooltip.Tooltip.TYPE]: tooltip.Tooltip },
    children: {
      [TOOLTIP_KEY]: {
        type: tooltip.Tooltip.TYPE,
        state,
      },
    },
  });
  return { recorder, component: h.child<tooltip.Tooltip>(TOOLTIP_KEY) };
};

// noBreak finds no closed break under the cursor.
const noBreak = () => null;

const found = (key: string, y: number): line.DrawnFindResult => ({
  ...FOUND,
  key,
  label: key,
  value: { x: 1, y },
  position: { x: 0.5, y: Number.isFinite(y) ? 0.5 : NaN },
});

describe("Tooltip", () => {
  describe("layout", () => {
    const CTX = {
      hiddenAt: noBreak,
      region: REGION,
      canvases: ["upper2d" as const],
      pointer: CURSOR,
    };

    it("should lay out the line nearest the pointer and set no state", () => {
      const { component } = mount();
      const near = found("near", 1);
      const far = { ...found("far", 2), position: { x: 0.5, y: 0.1 } };
      const layout = component.layout({ ...CTX, findByXDecimal: () => [near, far] });
      expect(layout.cursor).toEqual(CURSOR);
      expect(layout.values.map(({ key }) => key)).toEqual(["near", "far"]);
      expect(layout.hovered?.key).toEqual("near");
      expect(component.state.hovered).toBeNull();
    });

    it("should mark only the values of the lines near the pointer", () => {
      const { component } = mount();
      const near = found("near", 1);
      // A gap puts this line's nearest sample far from the pointer, at the same height.
      const gap = { ...found("gap", 1), position: { x: 0.1, y: 0.5 }, near: false };
      const layout = component.layout({ ...CTX, findByXDecimal: () => [gap, near] });
      expect(layout.values.map(({ key }) => key)).toEqual(["gap", "near"]);
      expect(layout.marked.map(({ key }) => key)).toEqual(["near"]);
      expect(layout.hovered?.key).toEqual("near");
    });

    it("should lay out nothing with no pointer", () => {
      const { component } = mount();
      const layout = component.layout({
        ...CTX,
        pointer: null,
        findByXDecimal: () => [FOUND],
      });
      expect(layout.cursor).toBeNull();
      expect(layout.hovered).toBeNull();
    });
  });

  it("should draw its rule at the cursor, not at the nearest sample", () => {
    const { recorder, component } = mount();
    // The sample sits at x = 200 px.
    frame(
      component,
      { hiddenAt: noBreak, findByXDecimal: () => [FOUND], region: REGION },
      { x: 207, y: 100 },
    );
    expect(ruleXs(recorder)).toEqual([207]);
  });

  it("should not move its rule or mark a line with a gap under the cursor", () => {
    const { recorder, component } = mount();
    const gap = { ...found("gap", 3), position: { x: 0.1, y: 0.2 }, near: false };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [found("near", 2), gap],
      region: REGION,
    });
    expect(ruleXs(recorder)).toEqual([CURSOR.x]);
    expect(texts(recorder)).toEqual(expect.arrayContaining(["near", "gap"]));
    const nearOnly = mount();
    frame(nearOnly.component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [found("near", 2)],
      region: REGION,
    });
    expect(arcs(recorder)).toBe(arcs(nearOnly.recorder));
  });

  it("should mark sparse lines whose samples are far from the cursor", () => {
    const { recorder, component } = mount();
    const a = { ...found("a", 1), position: { x: 0.3, y: 0.2 } };
    const b = { ...found("b", 2), position: { x: 0.7, y: 0.8 } };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [a, b],
      region: REGION,
    });
    const one = mount();
    frame(one.component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [a],
      region: REGION,
    });
    expect(arcs(recorder)).toBe(2 * arcs(one.recorder));
  });

  it("should take the time of the heading from the marked values only", () => {
    const { recorder, component } = mount({ relative: true });
    const near = { ...FOUND, key: "near", value: { x: 1e9, y: 2 } };
    const gap = { ...FOUND, key: "gap", value: { x: 5e9, y: 2 }, near: false };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [near, gap],
      region: REGION,
    });
    expect(texts(recorder)).toContain("T+1.000 s");
  });

  it("should list every value without a dot when no line is near the cursor", () => {
    const { recorder, component } = mount({ relative: true });
    const a = { ...FOUND, key: "a", label: "a", value: { x: 1e9, y: 2 }, near: false };
    const b = { ...FOUND, key: "b", label: "b", value: { x: 3e9, y: 2 }, near: false };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [a, b],
      region: REGION,
    });
    expect(ruleXs(recorder)).toEqual([CURSOR.x]);
    expect(arcs(recorder)).toBe(0);
    expect(texts(recorder)).toEqual(expect.arrayContaining(["a", "b", "T+2.000 s"]));
  });

  it("should list a non-finite value without a dot", () => {
    const { recorder, component } = mount();
    const results = [
      found("finite", 2),
      found("nan", NaN),
      found("inf", Infinity),
      found("negInf", -Infinity),
    ];
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => results,
      region: REGION,
    });
    expect(texts(recorder)).toEqual(
      expect.arrayContaining(["finite", "2", "nan", "NaN", "inf", "∞", "negInf", "-∞"]),
    );
    const finiteOnly = mount();
    frame(finiteOnly.component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [results[0]],
      region: REGION,
    });
    expect(arcs(recorder)).toBe(arcs(finiteOnly.recorder));
  });

  it("should list every line when all of them fit in the plot", () => {
    const { recorder, component } = mount();
    const results = ["a", "b", "c"].map((k) => found(k, 1));
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => results,
      region: REGION,
    });
    expect(texts(recorder)).toEqual(expect.arrayContaining(["a", "b", "c"]));
    expect(texts(recorder).some((t) => t.endsWith("more"))).toBe(false);
  });

  it("should show each value with the units of its line", () => {
    const { recorder, component } = mount();
    const results = [{ ...found("a", 1), units: "bar" }, found("b", 2)];
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => results,
      region: REGION,
    });
    expect(texts(recorder)).toEqual(expect.arrayContaining(["1 bar", "2"]));
  });

  it("should end with the count of lines that do not fit in the plot", () => {
    const { recorder, component } = mount();
    const results = Array.from({ length: 12 }, (_, i) => found(`line-${i}`, i));
    // 100 px holds 5 items: the time, 3 lines, and "and 9 more".
    const region = box.construct(0, 0, 400, 100);
    frame(component, { hiddenAt: noBreak, findByXDecimal: () => results, region });
    const labels = texts(recorder).filter((t) => t.startsWith("line-"));
    expect(labels).toHaveLength(3);
    expect(texts(recorder)).toContain("and 9 more");
  });

  it("should head the list with the time from zero on a relative axis", () => {
    const { recorder, component } = mount({ relative: true });
    const result = { ...FOUND, value: { x: 1.25e9, y: 2 } };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [result],
      region: REGION,
    });
    expect(texts(recorder)).toContain("T+1.250 s");
  });

  it("should list each range under its channel, from the highest value", () => {
    const { recorder, component } = mount({ relative: true });
    const entry = (
      channel: string,
      range: string,
      y: number,
    ): line.DrawnFindResult => ({
      ...found(`${channel}/${range}`, y),
      label: channel,
      tooltipGroup: channel,
      tooltipLabel: range,
    });
    const results = [
      entry("ch1", "r1", 1),
      entry("ch1", "r2", 3),
      entry("ch2", "r1", 5),
      entry("ch2", "r2", 4),
    ];
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => results,
      region: REGION,
    });
    expect(texts(recorder).filter((t) => /^(ch|r)\d$/.test(t))).toEqual([
      "ch1",
      "r2",
      "r1",
      "ch2",
      "r1",
      "r2",
    ]);
  });

  it("should keep two lines that share a label under their own headings", () => {
    const { recorder, component } = mount({ relative: true });
    const entry = (line: string, range: string, y: number): line.DrawnFindResult => ({
      ...found(`${line}/${range}`, y),
      label: "pressure",
      tooltipGroup: line,
      tooltipLabel: range,
    });
    const results = [entry("a", "r1", 1), entry("b", "r1", 2)];
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => results,
      region: REGION,
    });
    expect(texts(recorder).filter((t) => t === "pressure")).toHaveLength(2);
  });

  it("should draw nothing and clear the hovered line once the pointer leaves", () => {
    const { recorder, component } = mount({ hovered: { key: FOUND.key, x: 1 } });
    frame(
      component,
      { hiddenAt: noBreak, findByXDecimal: () => [FOUND], region: REGION },
      null,
    );
    expect(texts(recorder)).toEqual([]);
    expect(component.state.hovered).toBeNull();
  });

  it("should draw values with tabular digits and labels without", () => {
    const { recorder, component } = mount();
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [found("pressure", 2)],
      region: REGION,
    });
    expect(canvasTest.fontOf(recorder, "2")).toContain("Inter Tabular");
    expect(canvasTest.fontOf(recorder, "pressure")).not.toContain("Inter Tabular");
  });

  it("should draw the entry of the line under the cursor in bold", () => {
    const { recorder, component } = mount();
    const near = found("near", 1);
    const far = { ...found("far", 2), position: { x: 0.5, y: 0.1 } };
    const props = {
      hiddenAt: noBreak,
      findByXDecimal: () => [near, far],
      region: REGION,
    };
    frame(component, props);
    frame(component, props);
    expect(canvasTest.fontOf(recorder, "near")).toContain("700");
    expect(canvasTest.fontOf(recorder, "far")).not.toContain("700");
  });

  it("should stop growing at a label wider than its cap", () => {
    const widthOf = (label: string): number => {
      const { recorder, component } = mount();
      frame(component, {
        hiddenAt: noBreak,
        findByXDecimal: () => [{ ...found(label, 2) }],
        region: box.construct(0, 0, 4000, 200),
      });
      const call = recorder.upper2d.calls.find((c) => c.op === "roundRect");
      if (call == null) throw new Error("the tooltip drew no container");
      return Number(call.args[2]);
    };
    expect(widthOf("x".repeat(100))).toBe(widthOf("x".repeat(200)));
    expect(widthOf("x".repeat(10))).toBeLessThan(widthOf("x".repeat(100)));
  });

  it("should keep each label clear of its value whatever width the font gives", () => {
    // Digits measure much wider than letters, as no single width a character can hold.
    const width = (value: string, font: string): number =>
      value.length * (font.includes("Tabular") ? 20 : 8);
    const { recorder, component } = mount();
    vi.spyOn(recorder.text, "width").mockImplementation(width);
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [found("pressure", 123456)],
      region: REGION,
    });
    const rows = canvasTest.labeledValues(recorder);
    expect(rows.map(({ value }) => value.text)).toContain("123456");
    rows.forEach(({ label, value }) =>
      expect(label.x + width(label.text, label.font)).toBeLessThanOrEqual(
        value.x - width(value.text, value.font),
      ),
    );
  });

  it("should leave out a line with no sample under the cursor", () => {
    const { recorder, component } = mount();
    const missing = { ...found("missing", NaN), value: { x: NaN, y: NaN } };
    frame(component, {
      hiddenAt: noBreak,
      findByXDecimal: () => [FOUND, missing],
      region: REGION,
    });
    expect(texts(recorder)).not.toContain("missing");
  });

  it("should draw its rule in the current theme's color after a theme change", () => {
    const recorder = canvasTest.record();
    const h = renderAether(Requestor, {
      state: {},
      theming: { theme: DARK, fontURLs: [] },
      render: recorder,
      registry: { [tooltip.Tooltip.TYPE]: tooltip.Tooltip },
      children: {
        [TOOLTIP_KEY]: {
          type: tooltip.Tooltip.TYPE,
          state: {},
        },
      },
    });
    const component = h.child<tooltip.Tooltip>(TOOLTIP_KEY);
    const draw = (): void =>
      frame(component, {
        hiddenAt: noBreak,
        findByXDecimal: () => [FOUND],
        region: REGION,
      });
    draw();
    expect(strokeStyles(recorder)).toContain(color.hex(DARK.colors.gray.l7));
    const provider = h.providers.theming!;
    provider._updateState({
      path: [provider.key],
      type: theming.Provider.TYPE,
      state: { theme: LIGHT, fontURLs: [] },
      create: () => {
        throw new Error("should not create");
      },
    });
    recorder.clear();
    draw();
    expect(strokeStyles(recorder)).toContain(color.hex(LIGHT.colors.gray.l7));
  });

  describe("over a closed break", () => {
    const HIDDEN = {
      lower: Number(TimeStamp.seconds(1000).valueOf()),
      upper: Number(TimeStamp.seconds(1000).add(TimeSpan.hours(23)).valueOf()),
    };

    it("should list the time the break hides and how to show it", () => {
      const { recorder, component } = mount();
      frame(component, {
        hiddenAt: () => HIDDEN,
        findByXDecimal: () => [FOUND],
        region: REGION,
      });
      const [from, to] = [HIDDEN.lower, HIDDEN.upper].map((n) => {
        const t = new TimeStamp(n);
        const [date, time] = [t.toString("date", "local"), t.toString("time", "local")];
        return `${date}, ${t.localYear} ${time}`;
      });
      expect(texts(recorder)).toEqual([
        "Hidden",
        "23h",
        "From",
        from,
        "To",
        to,
        "Click to show",
      ]);
      expect(arcs(recorder)).toBe(0);
    });

    it("should clear the hovered line", () => {
      const { component } = mount({ hovered: { key: FOUND.key, x: 1 } });
      frame(component, {
        hiddenAt: () => HIDDEN,
        findByXDecimal: () => [FOUND],
        region: REGION,
      });
      expect(component.state.hovered).toBeNull();
    });
  });
});
