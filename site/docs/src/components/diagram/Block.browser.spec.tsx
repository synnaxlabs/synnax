// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { computed } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Diagram } from "@/components/diagram";
import { layout } from "@/components/diagram/layout";

const PHONE = 360;
const COMPUTER = 1280;
// The article column on a phone that wide.
const PHONE_COLUMN = 324;
const MIN_TEXT_SIZE = 10;

const NODES: layout.Node[] = [
  { key: "a", label: "Schematic", icon: Icon.Schematic, column: 0 },
  { key: "b", label: "Arc automation", icon: Icon.Arc, column: 0 },
  { key: "c", label: "Python script", icon: Icon.Python, column: 0 },
  {
    key: "channel",
    label: "press_vlv_cmd",
    caption: "command channel",
    icon: Icon.Channel,
    column: 1,
  },
];
const EDGES = ["a", "b", "c"].map((from) => ({ from, to: "channel" }));

// Three blocks in a row, so a longer label makes a wider diagram.
const chain = (labelLength: number): layout.Node[] =>
  [0, 1, 2].map((column) => ({
    key: `${column}`,
    label: "m".repeat(labelLength),
    caption: "caption",
    column,
  }));
const CHAIN_EDGES = [
  { from: "0", to: "1" },
  { from: "1", to: "2" },
];

const shown = (container: Element): SVGSVGElement[] =>
  [...container.querySelectorAll<SVGSVGElement>(".block-diagram__svg")].filter(
    (svg) => computed(svg, "display") !== "none",
  );

const textSize = (svg: SVGSVGElement): number => {
  const text = [
    ...svg.querySelectorAll(".block-diagram__label, .block-diagram__caption"),
  ];
  const scale = svg.getBoundingClientRect().width / svg.viewBox.baseVal.width;
  return Math.min(...text.map((el) => parseFloat(computed(el, "font-size")))) * scale;
};

const find = <E extends Element>(container: Element, selector: string): E => {
  const el = container.querySelector<E>(selector);
  if (el == null) throw new Error(`${selector} not found`);
  return el;
};

const setup = async (
  viewport: number,
  column: number,
  nodes = NODES,
  edges = EDGES,
): Promise<Element> => {
  await page.viewport(viewport, 844);
  const { container } = await render(
    <div style={{ width: column }}>
      <Diagram.Block title="Diagram" nodes={nodes} edges={edges} />
    </div>,
  );
  return container;
};

const paddingX = (el: Element): number =>
  parseFloat(computed(el, "padding-left")) + parseFloat(computed(el, "padding-right"));

describe("Block", () => {
  it("should keep its text readable on a phone", async () => {
    const container = await setup(PHONE, PHONE_COLUMN);
    const [svg] = shown(container);
    expect(textSize(svg)).toBeGreaterThanOrEqual(MIN_TEXT_SIZE);
  });

  it("should give its blocks the padding that the layout leaves for them", async () => {
    const container = await setup(PHONE, PHONE_COLUMN);
    const compact = find(container, ".block-diagram__content--compact");
    const full = find(
      container,
      ".block-diagram__svg--narrow .block-diagram__content:not(.block-diagram__content--compact)",
    );
    const label = "Schematic";
    const saved =
      layout.nodeWidth({ label }) - layout.nodeWidth({ label, compact: true });
    expect(paddingX(full) - paddingX(compact)).toBe(saved);
  });

  it("should fit the text of each compact block", async () => {
    const container = await setup(PHONE, PHONE_COLUMN);
    const blocks = [...container.querySelectorAll(".block-diagram__content--compact")];
    expect(blocks).toHaveLength(3);
    for (const el of blocks) expect(el.scrollWidth).toBeLessThanOrEqual(el.clientWidth);
  });

  it("should have less space at its sides on a phone than on a computer", async () => {
    const phone = paddingX(
      find(await setup(PHONE, PHONE_COLUMN), "figure.block-diagram"),
    );
    const computer = paddingX(
      find(await setup(COMPUTER, PHONE_COLUMN), "figure.block-diagram"),
    );
    expect(phone).toBeLessThan(computer);
  });

  it.each([
    ["narrow", PHONE, PHONE_COLUMN],
    ["wide", COMPUTER, 640],
  ])(
    "should show only the %s layout in a %i px window",
    async (name, viewport, column) => {
      const container = await setup(viewport, column);
      const svgs = shown(container);
      expect(svgs).toHaveLength(1);
      expect(svgs[0].classList).toContain(`block-diagram__svg--${name}`);
    },
  );

  it.each([10, 18, 20, 23, 27, 34])(
    "should keep labels of %i characters readable in a column of any width",
    async (length) => {
      const container = await setup(COMPUTER, 400, chain(length), CHAIN_EDGES);
      const column = find<HTMLElement>(container, "div");
      for (let width = 400; width <= 1000; width += 5) {
        column.style.width = `${width}px`;
        const svgs = shown(container);
        expect(svgs).toHaveLength(1);
        expect(textSize(svgs[0]), `${width} px`).toBeGreaterThanOrEqual(MIN_TEXT_SIZE);
      }
    },
  );

  it.each([10, 18, 20, 23])(
    "should keep the wide layout of labels of %i characters where it fits",
    async (length) => {
      const container = await setup(COMPUTER, 1000, chain(length), CHAIN_EDGES);
      const [svg] = shown(container);
      expect(svg.classList).toContain("block-diagram__svg--wide");
    },
  );

  it("should draw only the narrow layout when no column fits the wide one", async () => {
    const container = await setup(COMPUTER, 1000, chain(34), CHAIN_EDGES);
    expect(container.querySelectorAll(".block-diagram__svg")).toHaveLength(1);
    expect(shown(container)[0].classList).toContain("block-diagram__svg--narrow");
  });
});
