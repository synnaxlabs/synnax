// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { type color, type location, narrow } from "@synnaxlabs/x";
import { type Node as RFNode, type NodeProps, ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { commands, server } from "vitest/browser";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";

const ORIENTATIONS: location.Outer[] = ["left", "right", "top", "bottom"];
const SCALES = [1, 2];
const COLOR = "#3e8ef7";
// General widgets, tanks, and cylinders draw from their config, not a fixed drawing.
const EXCLUDED_GROUP = "general";
const EXCLUDED_VARIANTS = new Set(["tank", "cylinder"]);
const SHAPES = "path, rect, circle, ellipse, line, polyline, polygon, text";
const GEOMETRY = [
  "d",
  "x",
  "y",
  "width",
  "height",
  "rx",
  "ry",
  "cx",
  "cy",
  "r",
  "x1",
  "y1",
  "x2",
  "y2",
  "points",
  "transform",
];
const PAINT = [
  "stroke",
  "fill",
  "stroke-width",
  "stroke-linecap",
  "stroke-dasharray",
  "vector-effect",
];
const TEXT = ["font", "text-anchor", "dominant-baseline"];

interface DrawingProps {
  orientation: location.Outer;
  scale: number;
  strokeColor?: color.Crude;
}

interface Case extends Record<string, unknown> {
  variant: string;
  name: string;
  props: DrawingProps;
}

interface Drawn {
  box: string;
  handles: Record<string, string>;
  shapes: string[];
}

interface Fingerprint {
  root: string;
  geometry: string[];
  cases: Record<string, Drawn>;
}

// An alias has no item in the toolbar, but the nodes that store it still draw it.
const aliasesOf = (symbols: string[]): string[] =>
  [...Node.ALIASES].flatMap(([alias, name]) => (symbols.includes(name) ? [alias] : []));

const FAMILIES = Node.GROUPS.filter(({ key }) => key !== EXCLUDED_GROUP).map(
  ({ key, symbols }) => ({
    key,
    variants: [...symbols, ...aliasesOf(symbols)].filter(
      (v) => !EXCLUDED_VARIANTS.has(v),
    ),
  }),
);

const createCases = (variant: string): Case[] =>
  ORIENTATIONS.flatMap((orientation) =>
    SCALES.flatMap((scale) =>
      [undefined, COLOR].map((strokeColor) => ({
        variant,
        name: [orientation, `x${scale}`, strokeColor && "colored"]
          .filter(Boolean)
          .join(" "),
        props: { orientation, scale, strokeColor },
      })),
    ),
  );

// A built-in with clicks draws in the button of a toggle.
const Drawing = ({
  data: { variant, props },
}: NodeProps<RFNode<Case>>): ReactElement => {
  const spec = Node.BUILTINS.get(variant);
  if (spec == null) throw new Error(`${variant} is not a built-in`);
  const { orientation, scale, strokeColor } = props;
  const drawing = (
    <Node.Custom.Drawing
      spec={spec}
      builtin
      strokeColor={strokeColor}
      orientation={orientation}
      scale={scale}
    />
  );
  if (spec.interactions.length === 0)
    return <Node.Primitive.Div>{drawing}</Node.Primitive.Div>;
  return <Node.Toggle.Button orientation={orientation}>{drawing}</Node.Toggle.Button>;
};

const NODE_TYPES = { drawing: Drawing };

const round = (value: number): number => Math.round(value * 100) / 100;

// WebKit bounds an arc a few thousandths of a pixel differently on some hosts, which
// can round a box one step off. A measured number within one step keeps its recorded
// value.
const STEP_TOLERANCE = 0.015;
const NUMBER = /^-?\d+(?:\.\d+)?$/;
const PAINT_SEPARATOR = " | ";

/** @returns the measure with each number near its recorded number set to it. */
const settleMeasure = (now: string, then?: string): string => {
  if (then == null) return now;
  const recorded = then.split(" ");
  return now
    .split(" ")
    .map((token, i) =>
      NUMBER.test(token) &&
      NUMBER.test(recorded[i] ?? "") &&
      Math.abs(Number(token) - Number(recorded[i])) <= STEP_TOLERANCE
        ? recorded[i]
        : token,
    )
    .join(" ");
};

// Only the place of a shape is measured. Its paint values are exact.
const settleShape = (now: string, then?: string): string => {
  const [place, ...paint] = now.split(PAINT_SEPARATOR);
  const recorded = then?.split(PAINT_SEPARATOR)[0];
  return [settleMeasure(place, recorded), ...paint].join(PAINT_SEPARATOR);
};

const settleDrawn = (now: Drawn, then?: Partial<Drawn>): Drawn => ({
  box: settleMeasure(now.box, then?.box),
  handles: Object.fromEntries(
    Object.entries(now.handles).map(([id, h]) => [
      id,
      settleMeasure(h, then?.handles?.[id]),
    ]),
  ),
  shapes: now.shapes.map((s, i) => settleShape(s, then?.shapes?.[i])),
});

/** Sets each measure of the record near its recorded value to that value. */
const settle = (
  record: Record<string, Fingerprint>,
  recorded: Record<string, Partial<Fingerprint>>,
): void => {
  Object.entries(record).forEach(([variant, { cases }]) =>
    Object.entries(cases).forEach(([name, drawn]) => {
      cases[name] = settleDrawn(drawn, recorded[variant]?.cases?.[name]);
    }),
  );
};

// The read command resolves a path from the package root, not from this file.
const readRecord = async (
  path: string,
): Promise<Record<string, Partial<Fingerprint>>> => {
  try {
    return JSON.parse(await commands.readFile(`src/schematic/node/${path}`));
  } catch (e) {
    if (!(e instanceof Error)) throw new Error(String(e), { cause: e });
    if (e.message.includes("ENOENT")) return {};
    throw e;
  }
};

// A computed color has more digits than its math keeps the same on each platform.
const roundAll = (text: string): string =>
  text.replace(/\d+\.\d+/g, (n) => round(Number(n)).toString());

/** @returns the left, top, width, and height of the element from the origin. */
const box = (el: Element, origin: DOMRect): string => {
  const { left, top, width, height } = el.getBoundingClientRect();
  return [left - origin.left, top - origin.top, width, height].map(round).join(" ");
};

const center = (el: Element, origin: DOMRect): string => {
  const { left, top, width, height } = el.getBoundingClientRect();
  const x = left + width / 2 - origin.left;
  return [x, top + height / 2 - origin.top].map(round).join(" ");
};

const geometry = (el: Element): string =>
  [
    el.tagName,
    ...GEOMETRY.filter((a) => el.hasAttribute(a)).map(
      (a) => `${a}=${el.getAttribute(a)}`,
    ),
    el.textContent,
  ]
    .filter(Boolean)
    .join(" ");

// Font hinting changes glyph widths on each platform, so text records its anchor and
// the properties that place and size its glyphs, not its box.
const place = (el: Element, origin: DOMRect, style: CSSStyleDeclaration): string => {
  if (!(el instanceof SVGTextElement)) return box(el, origin);
  const matrix = el.getScreenCTM();
  if (matrix == null) throw new Error("text has no screen matrix");
  const { x, y } = new DOMPoint(
    el.x.baseVal.getItem(0).value,
    el.y.baseVal.getItem(0).value,
  ).matrixTransform(matrix);
  const anchor = [x - origin.left, y - origin.top].map(round).join(" ");
  return [anchor, ...TEXT.map((p) => style.getPropertyValue(p))].join(" ");
};

const paint = (el: Element, origin: DOMRect): string => {
  const style = getComputedStyle(el);
  const values = PAINT.map((p) => roundAll(style.getPropertyValue(p)));
  return [place(el, origin, style), ...values].join(" | ");
};

const measure = (node: Element): Omit<Fingerprint, "cases"> & { drawn: Drawn } => {
  const origin = node.getBoundingClientRect();
  const svg = node.querySelector("svg");
  if (svg == null || node.firstElementChild == null)
    throw new Error(`node ${node.getAttribute("data-id")} drew nothing`);
  const shapes = Array.from(svg.querySelectorAll(SHAPES));
  const handles = Array.from(node.querySelectorAll(".react-flow__handle"), (h) => [
    h.getAttribute("data-handleid"),
    `${h.getAttribute("data-handlepos")} ${center(h, origin)}`,
  ]);
  return {
    root: node.firstElementChild.tagName.toLowerCase(),
    geometry: shapes.map(geometry),
    drawn: {
      box: box(svg, origin),
      handles: Object.fromEntries(handles),
      shapes: shapes.map((s) => paint(s, origin)),
    },
  };
};

/** Draws each case as a node of one flow and adds its fingerprint to the record. */
const draw = async (cases: Case[], record: Record<string, Fingerprint>) => {
  const nodes = cases.map((data, i) => ({
    id: i.toString(),
    type: "drawing",
    position: { x: 0, y: 0 },
    data,
  }));
  // A sensor's display and core move, so its drawing draws inside a MotionProvider.
  const { container, unmount } = await renderThemed(
    <Node.Custom.MotionProvider>
      <div style={{ width: 800, height: 800 }}>
        <ReactFlow
          className={CSS.B("schematic")}
          nodes={nodes}
          nodeTypes={NODE_TYPES}
          defaultViewport={{ x: 0, y: 0, zoom: 1 }}
        />
      </div>
    </Node.Custom.MotionProvider>,
  );
  const rendered = await vi.waitFor(() => {
    const els = container.querySelectorAll(".react-flow__node");
    expect(els).toHaveLength(cases.length);
    return els;
  });
  rendered.forEach((node) => {
    const { variant, name } = cases[Number(node.getAttribute("data-id"))];
    const { drawn, ...rest } = measure(node);
    record[variant] ??= { ...rest, cases: {} };
    record[variant].cases[name] = drawn;
  });
  await unmount();
};

const sortKeys = (_: string, value: unknown): unknown =>
  narrow.isObject(value)
    ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1)))
    : value;

describe("settle", () => {
  const drawn = (box: string, shape: string): Drawn => ({
    box,
    handles: { 1: `top ${box.split(" ")[0]} 3` },
    shapes: [shape],
  });

  it("should keep a recorded measure within one step", () => {
    const record = {
      v: { root: "div", geometry: [], cases: { a: drawn("1 39.03", "2.01 | 2px") } },
    };
    settle(record, { v: { cases: { a: drawn("1 39.02", "2 | 2px") } } });
    expect(record.v.cases.a).toEqual(drawn("1 39.02", "2 | 2px"));
  });

  it("should keep a received measure more than one step off", () => {
    const record = {
      v: { root: "div", geometry: [], cases: { a: drawn("1 39.05", "2 | 2px") } },
    };
    settle(record, { v: { cases: { a: drawn("1 39.02", "2 | 2px") } } });
    expect(record.v.cases.a.box).toEqual("1 39.05");
  });

  it("should keep a received paint value within one step", () => {
    const shape = "2 | oklch(0.65 0.18 256.52) | 2.01px";
    const record = {
      v: { root: "div", geometry: [], cases: { a: drawn("1 2", shape) } },
    };
    settle(record, {
      v: { cases: { a: drawn("1 2", "2 | oklch(0.65 0.19 256.52) | 2px") } },
    });
    expect(record.v.cases.a.shapes).toEqual([shape]);
  });

  it("should keep a measure near its record when another case is new", () => {
    const record = {
      v: {
        root: "div",
        geometry: [],
        cases: { a: drawn("1 39.03", "2 | 2px"), b: drawn("5 5", "2 | 2px") },
      },
    };
    settle(record, { v: { cases: { a: drawn("1 39.02", "2 | 2px") } } });
    expect(record.v.cases.a.box).toEqual("1 39.02");
    expect(record.v.cases.b.box).toEqual("5 5");
  });

  it("should read the record of a family", async () => {
    const path = `__snapshots__/drawings/${FAMILIES[0].key}.${server.browser}.json`;
    expect(Object.keys(await readRecord(path))).not.toHaveLength(0);
  });
});

// The time to draw grows with the number of nodes, so a large family draws in parts,
// and each part has its own test timeout.
const PART_SIZE = 24;

const partsOf = (variants: string[]): string[][] =>
  Array.from({ length: Math.ceil(variants.length / PART_SIZE) }, (_, i) =>
    variants.slice(i * PART_SIZE, (i + 1) * PART_SIZE),
  );

describe("Drawings", () => {
  describe.each(FAMILIES)("$key", ({ key, variants }) => {
    const record: Record<string, Fingerprint> = {};

    it.each(partsOf(variants).map((part) => ({ part, first: part[0] })))(
      "should draw the variants from $first",
      async ({ part }) => {
        await draw(
          part.flatMap((v) => createCases(v)),
          record,
        );
      },
    );

    it("should draw each variant as recorded", async () => {
      // A part that failed or did not run must not shorten the record on an update.
      expect(Object.keys(record).sort(), "each part must draw first").toEqual(
        [...variants].sort(),
      );
      const path = `__snapshots__/drawings/${key}.${server.browser}.json`;
      settle(record, await readRecord(path));
      await expect(`${JSON.stringify(record, sortKeys, 2)}\n`).toMatchFileSnapshot(
        path,
      );
    });
  });
});
