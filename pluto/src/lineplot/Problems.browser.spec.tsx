// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  computed,
  renderThemed,
  resolve,
  withMotion,
} from "@synnaxlabs/lyra/styletest";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { color, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { type ReactElement, useEffect } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";

interface LineProps {
  lineKey: string;
  label: string;
  group?: string;
  /** What the line lost, by the kind of report. */
  lost?: "stale" | "missing" | "unreadable" | "deleted";
}

const PlotLine = ({ lineKey, label, group = "Y1", lost }: LineProps): null => {
  const { setLine, removeLine } = LinePlot.useContext("Line");
  useEffect(() => {
    setLine({
      key: lineKey,
      color: color.construct("#ff0000"),
      label,
      visible: true,
      legendGroup: group,
      axis: "y1",
    });
    return () => removeLine(lineKey);
  }, [lineKey, label, group]);
  Problem.useReport(lineKey, {
    name: label,
    stale: [],
    missing: [],
    unmatched: [],
    unreadable: [],
    deleted: [],
    ...(lost != null && { [lost]: [1] }),
  });
  return null;
};

const SIMPLE: LineProps[] = [
  { lineKey: "a", label: "Fuel tank pressure", lost: "stale" },
  { lineKey: "b", label: "Flow" },
  { lineKey: "c", label: "Temp", lost: "unreadable" },
];
const GROUPED = SIMPLE.map((l, i) => ({ ...l, group: i === 1 ? "Y2" : "Y1" }));
const RANGES: LinePlot.LegendRange[] = [{ key: "Y1", name: "Hotfire 1" }];

const setup = async (
  lines: LineProps[],
  props: LinePlot.LegendProps = {},
): Promise<{
  update: (lines: LineProps[], next?: LinePlot.LegendProps) => Promise<void>;
}> => {
  const Wrapper = await createAsyncSynnaxWrapper({
    client: null,
    additionalRegistry: lineplot.REGISTRY,
    renderContext: canvasTest.record(),
  });
  const view = (shown: LineProps[], next: LinePlot.LegendProps): ReactElement => (
    <Wrapper>
      <Tooltip.Config delay={TimeSpan.ZERO}>
        <Problem.Provider visible editable={false}>
          <div style={{ position: "relative", width: 700, height: 400 }}>
            <LinePlot.Frame aetherKey="plot">
              {shown.map((l): ReactElement => (
                <PlotLine key={l.lineKey} {...l} />
              ))}
              <LinePlot.Legend onLineVisibleChange={vi.fn()} {...next} />
            </LinePlot.Frame>
          </div>
        </Problem.Provider>
      </Tooltip.Config>
    </Wrapper>
  );
  const { rerender } = await renderThemed(view(lines, props));
  return {
    update: async (next, nextProps = props) => await rerender(view(next, nextProps)),
  };
};

const entry = (key: string): HTMLElement => {
  const el = document.querySelector<HTMLElement>(`[data-menu-key="${key}"]`);
  assertDefined(el, `no entry ${key}`);
  return el;
};

const clock = (key: string): HTMLElement => {
  const el = entry(key).querySelector<HTMLElement>(".pluto-legend-problem");
  assertDefined(el, `no badge in entry ${key}`);
  return el;
};

const eye = (key: string): HTMLElement => {
  const el = entry(key).querySelector<HTMLElement>(".pluto-visible-toggle");
  assertDefined(el, `no eye in entry ${key}`);
  return el;
};

const right = (el: Element): number => el.getBoundingClientRect().right;
const left = (el: Element): number => el.getBoundingClientRect().left;

const settled = async (key = "a"): Promise<void> => {
  await expect.poll(() => document.querySelector(".pluto-legend-problem")).toBeTruthy();
  await expect.poll(() => entry(key)).toBeTruthy();
};

const reasons = (): string[] =>
  [...document.querySelectorAll(".pluto-problem-reason")].map((el) => el.textContent);

const LAYOUTS: Array<[string, LineProps[], LinePlot.LegendProps]> = [
  ["one group", SIMPLE, {}],
  ["one group for each axis", GROUPED, {}],
  ["one group for each range", SIMPLE, { ranges: RANGES }],
];

describe("problems of a line plot", () => {
  // The pointer can rest where a legend mounts, from the spec before this one.
  beforeEach(async () => await userEvent.unhover(document.body));

  describe("clock", () => {
    it.each(LAYOUTS)(
      "should line up the clocks before the eyes in %s",
      async (_, lines, props) => {
        await setup(lines, props);
        await settled();
        await userEvent.hover(entry("b"));
        expect(right(clock("c"))).toBeCloseTo(right(clock("a")), 0);
        expect(left(clock("c"))).toBeCloseTo(left(clock("a")), 0);
        for (const key of ["a", "c"]) {
          expect(right(clock(key))).toBeLessThanOrEqual(left(eye(key)) + 0.5);
          expect(right(eye(key))).toBeCloseTo(right(entry(key)), 0);
        }
        // An entry with no clock keeps its eye in the same column.
        expect(right(eye("b"))).toBeCloseTo(right(entry("b")), 0);
      },
    );

    it("should share the column of the T0 badge of a range", async () => {
      const [range] = RANGES;
      const start = TimeStamp.seconds(10);
      await setup(SIMPLE, {
        ranges: [{ ...range, start, zero: start.add(TimeSpan.seconds(5)) }],
        onRangeVisibleChange: vi.fn(),
      });
      await settled();
      const badge = page.getByText("T0", { exact: true }).element();
      for (const key of ["a", "c"])
        expect(right(clock(key))).toBeCloseTo(right(badge), 0);
    });

    it("should not move as the eyes come and go", async () => {
      await setup(SIMPLE);
      await settled();
      const before = [left(clock("a")), left(clock("c"))];
      await userEvent.hover(entry("b"));
      expect(eye("a").getBoundingClientRect().width).toBeGreaterThan(0);
      for (const [i, x] of [left(clock("a")), left(clock("c"))].entries())
        expect(x).toBeCloseTo(before[i], 0);
    });

    it("should be 12 px in an 18 px box on a solid ground, and move no entry", async () => {
      const { update } = await setup(SIMPLE.map((l) => ({ ...l, lost: undefined })));
      await expect
        .poll(() => document.querySelector('[data-menu-key="c"]'))
        .toBeTruthy();
      const tops = ["a", "b", "c"].map((key) => entry(key).getBoundingClientRect().top);
      await update(SIMPLE);
      await settled();
      for (const [i, key] of ["a", "b", "c"].entries())
        expect(entry(key).getBoundingClientRect().top).toBe(tops[i]);
      const { width } = clock("a").getBoundingClientRect();
      const glyph = clock("a").querySelector("svg");
      assertDefined(glyph);
      expect(width).toBeCloseTo(parseFloat(resolve("3rem", "width")), 0);
      expect(computed(glyph, "width")).toBe(resolve("2rem", "width"));
      expect(computed(clock("a"), "background-color")).toBe(
        resolve("var(--pluto-gray-l0)", "background-color"),
      );
    });

    it("should show none for a deleted channel, which the label names", async () => {
      await setup(SIMPLE.map((l, i) => (i === 1 ? { ...l, lost: "deleted" } : l)));
      await settled();
      expect(entry("b").querySelector(".pluto-legend-problem")).toBeNull();
    });

    it("should say what each badge means", async () => {
      await setup(SIMPLE);
      await settled();
      await expect.element(page.getByRole("img", { name: "Stale" })).toBeVisible();
      await expect.element(page.getByRole("img", { name: "Unknown" })).toBeVisible();
    });
  });

  describe("reason", () => {
    it.each(LAYOUTS)(
      "should show on the hover of a lost entry only in %s",
      async (_, lines, props) => {
        await setup(lines, props);
        await settled();
        await userEvent.hover(entry("b"));
        expect(reasons()).toEqual([]);
        await userEvent.hover(page.getByText("Fuel tank pressure"));
        await expect.poll(reasons).toHaveLength(1);
        await userEvent.hover(entry("b"));
        await expect.poll(reasons).toEqual([]);
      },
    );

    it("should show for a legend that comes after the plot, and after it regroups", async () => {
      const { update } = await setup([]);
      expect(document.querySelector(".pluto-legend")).toBeNull();
      await update(SIMPLE);
      await settled();
      await userEvent.hover(entry("a"));
      await expect.poll(reasons).toHaveLength(1);
      await userEvent.unhover(entry("a"));
      await update(GROUPED);
      await settled();
      await userEvent.hover(entry("c"));
      await expect.poll(reasons).toHaveLength(1);
    });

    it.each([
      ["the swatch", () => entry("a").querySelector(".lyra-color-swatch")],
      ["the label", () => entry("a").querySelector(".pluto-legend-entry__label")],
    ])("should close on a press on %s", async (_, target) => {
      await setup(SIMPLE, { onLineLabelChange: vi.fn(), onLineColorChange: vi.fn() });
      await settled();
      await userEvent.hover(entry("a"));
      await expect.poll(reasons).toHaveLength(1);
      const el = target();
      assertDefined(el);
      await userEvent.click(el);
      await expect.poll(reasons).toEqual([]);
    });

    it("should leave the hover of a line to its caller", async () => {
      const onHoverChange = vi.fn();
      await setup(SIMPLE, { onHoverChange });
      await settled();
      await userEvent.hover(entry("a"));
      expect(onHoverChange).toHaveBeenLastCalledWith("a");
    });
  });

  describe("fade", () => {
    it("should ease the entries that fade, both ways", async () => {
      const { update } = await setup(SIMPLE);
      await settled();
      const motion = () => withMotion(() => computed(entry("b"), "transition"));
      expect(motion()).toMatch(/^opacity 0.16s/);
      expect(computed(entry("b"), "opacity")).toBe("1");
      await update(SIMPLE, { isFaded: (key) => key !== "a" });
      await expect.poll(() => computed(entry("b"), "opacity")).toBe("0.4");
      expect(motion()).toMatch(/^opacity 0.16s/);
      expect(computed(entry("a"), "opacity")).toBe("1");
      await update(SIMPLE, {});
      await expect.poll(() => computed(entry("b"), "opacity")).toBe("1");
    });
  });
});
