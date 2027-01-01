// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, renderThemed, withMotion } from "@synnaxlabs/lyra/styletest";
import type { ReactElement } from "react";
import { assert, describe, expect, it, onTestFinished } from "vitest";
import { commands } from "vitest/browser";

import { CSS } from "@/css";
import { Command } from "@/vis/command";

const COLOR = CSS.variable("symbol-color");

const PARTS = ["end", "middle", "head"] as const;

const partsOf = (container: Element): SVGElement[] =>
  PARTS.map((name) => {
    const part = container.querySelector<SVGElement>(`.pluto--${name}`);
    assert(part != null);
    return part;
  });

// The line that the theme draws for a symbol whose color is the CSS value rgb.
const Line = ({ rgb }: { rgb?: string }): ReactElement => (
  <svg>
    <path className="lyra-symbol-colored" style={{ [COLOR]: rgb }} data-line />
  </svg>
);

const lineOf = (container: Element): string => {
  const line = container.querySelector("[data-line]");
  assert(line != null);
  return computed(line, "stroke");
};

// A control of 80 by 24 pixels with a light round it.
const Boxed = (props: Command.BoxLightProps): ReactElement => (
  <div style={{ position: "relative", width: 80, height: 24 }}>
    <button style={{ width: "100%", height: "100%" }} type="button">
      Set
    </button>
    <Command.BoxLight {...props} />
  </div>
);

describe("Command.BoxLight", () => {
  it("should cover the border of its control from the inside", async () => {
    const { container } = await renderThemed(<Boxed />);
    for (const part of partsOf(container)) {
      assert(part instanceof SVGGeometryElement);
      const width = parseFloat(computed(part, "stroke-width"));
      const { x, y, width: w, height: h } = part.getBBox();
      expect(x - width / 2).toBeCloseTo(0);
      expect(y - width / 2).toBeCloseTo(0);
      expect(w + width).toBeCloseTo(80);
      expect(h + width).toBeCloseTo(24);
    }
  });

  it("should let each press through to its control", async () => {
    const { getByRole } = await renderThemed(<Boxed />);
    const button = getByRole("button").element();
    const { left, top } = button.getBoundingClientRect();
    expect(document.elementFromPoint(left + 1, top + 12)).toBe(button);
  });

  it.each<[string, Command.BoxLightProps, string]>([
    ["the primary color for a control with no color", {}, "var(--pluto-primary-z-rgb)"],
    ["the color of its control", { color: "#3b82f6" }, "59, 130, 246"],
  ])("should be %s", async (_, props, rgb) => {
    const { container } = await renderThemed(
      <>
        <Boxed {...props} />
        <Line rgb={rgb} />
      </>,
    );
    const [, , head] = partsOf(container);
    expect(computed(head, "stroke")).toBe(lineOf(container));
  });

  it("should contrast with a control that is filled with its color", async () => {
    const { container } = await renderThemed(<Boxed color="#facc15" solid />);
    const [, , head] = partsOf(container);
    const [r, g, b] = computed(head, "stroke")
      .match(/[\d.]+/g)!
      .map(Number);
    expect(r + g + b).toBeLessThan(200);
  });

  it("should keep the heads of its strokes together as they go round", async () => {
    const { container } = await renderThemed(<Boxed />);
    const heads = withMotion(() =>
      partsOf(container).map((part) => {
        const [animation] = part.getAnimations();
        assert(animation != null);
        animation.pause();
        const length = parseFloat(computed(part, "stroke-dasharray"));
        return [0, 400, 800, 1200].map((time) => {
          animation.currentTime = time;
          return length - parseFloat(computed(part, "stroke-dashoffset"));
        });
      }),
    );
    for (const head of heads)
      for (const [i, at] of [0, 25, 50, 75].entries()) expect(head[i]).toBeCloseTo(at);
  });

  it("should be a still line all round under reduced motion", async () => {
    await commands.emulateReducedMotion(true);
    onTestFinished(() => commands.emulateReducedMotion(false));
    const { container } = await renderThemed(<Boxed />);
    withMotion(() => {
      for (const part of partsOf(container)) {
        expect(part.getAnimations()).toHaveLength(0);
        expect(computed(part, "stroke-dasharray")).toBe("none");
      }
    });
  });
});

describe("Command.PathLight", () => {
  it.each([1, 0.5, 3])("should be as wide on a drawing of scale %d", async (scale) => {
    const { container } = await renderThemed(
      <svg width={100} height={100}>
        <g transform={`scale(${scale})`}>
          <Command.PathLight path="M0 0h10v10Z" scale={scale} />
        </g>
      </svg>,
    );
    for (const part of partsOf(container))
      expect(parseFloat(computed(part, "stroke-width")) * scale).toBeCloseTo(2.5);
  });

  it("should be the line color of a symbol that has no color", async () => {
    const { container } = await renderThemed(
      <>
        <svg>
          <Command.PathLight path="M0 0h10v10Z" scale={1} />
        </svg>
        <Line />
      </>,
    );
    const [, , head] = partsOf(container);
    expect(computed(head, "stroke")).toBe(lineOf(container));
  });
});
