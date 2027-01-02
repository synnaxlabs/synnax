// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import type { channel, schematic } from "@synnaxlabs/client";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";
import { type Node as RFNode, type NodeProps, ReactFlow } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { TelemTest } from "@/telem/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

// General widgets, tanks, and cylinders draw from their config, not a fixed drawing.
const EXCLUDED_GROUP = "general";
const EXCLUDED = new Set(["tank", "cylinder"]);
const SHAPES = "path, rect, circle, ellipse, line, polyline, polygon, text, use";
// The light theme darkens this color, so a paint shows whether it did.
const COLOR = color.construct("#a8f0c4");
// A symbol draws its white as the brightest ink of the theme.
const LIGHT = theme.themeZ.parse(theme.SYNNAX_THEMES.synnaxLight);
const INK = theme.legible(color.construct("#ffffff"), LIGHT);
const PLAIN = "plain";
const COLORED = "colored";
const CHANNEL: channel.Key = 1;

type Fields = Pick<
  Partial<schematic.SymbolNodeConfig>,
  "color" | "states" | "orientation" | "scale"
>;

interface Case extends Record<string, unknown> {
  name: string;
  look: string;
  fields: Fields;
}

interface Shape {
  geometry: string;
  paint: string;
}

interface Frame {
  size: string;
  /** matrix places the drawing in its node: it holds the turn and the scale. */
  matrix: string;
  /** handles holds the side and place of each handle by its key, which stored lines
   * attach to. */
  handles: Record<string, string>;
}

interface Drawn {
  frame: Frame;
  shapes: Shape[];
}

type Changes = Record<number, string>;

/** Recorded holds a plain symbol, and what each other look changes in its shapes. */
interface Recorded extends Frame {
  shapes: string[];
  looks: Record<string, Changes>;
  /** places holds the frame of the symbol in each turn and scale. */
  places: Record<string, string>;
}

const aliasesOf = (symbols: string[]): string[] =>
  [...Node.ALIASES].flatMap(([alias, name]) => (symbols.includes(name) ? [alias] : []));

const FAMILIES = Node.GROUPS.filter(({ key }) => key !== EXCLUDED_GROUP).map(
  ({ key, symbols }) => ({
    key,
    names: [...symbols, ...aliasesOf(symbols)].filter((name) => !EXCLUDED.has(name)),
  }),
);

const local = (key: string, v: number): schematic.StateBinding => ({
  key,
  source: { type: "local", value: v },
});

const MEDIUM: Fields = { color: { type: "fixed", value: COLOR } };

const PLACES: Record<string, Fields> = {
  top: { orientation: "top" },
  right: { orientation: "right" },
  bottom: { orientation: "bottom" },
  "left x2": { scale: 2 },
  "top x2": { orientation: "top", scale: 2 },
};

const valuesOf = (state: schematic.symbol.State): number[] =>
  state.type === "enumeration" ? [0, 1] : [state.bounds.lower, 60, state.bounds.upper];

const casesOf = (name: string): Case[] => {
  const states = Node.BUILTINS.get(name)?.states;
  if (states == null) throw new Error(`${name} is not a built-in`);
  const looks: [string, Fields][] = [
    [PLAIN, {}],
    ...Object.entries(PLACES),
    [COLORED, MEDIUM],
    ...states.flatMap((state) =>
      valuesOf(state).map((v): [string, Fields] => [
        `${state.key} ${v}`,
        { ...MEDIUM, states: [local(state.key, v)] },
      ]),
    ),
  ];
  if (states.length > 0)
    looks.push([
      "no data",
      {
        ...MEDIUM,
        states: states.map(({ key }) => ({
          key,
          source: { type: "channel", key: CHANNEL },
        })),
      },
    ]);
  return looks.map(([look, fields]) => ({ name, look, fields }));
};

const NOOP = (): void => {};

const Symbol = ({ id, data }: NodeProps<RFNode<Case>>): ReactElement => (
  <Node.REGISTRY.symbol.Node
    nodeKey={id}
    selected={false}
    config={Node.createConfig({
      variant: "symbol",
      spec: { type: "builtin", name: data.name },
      motionDisabled: true,
      ...data.fields,
    })}
    name=""
    onNameChange={NOOP}
    onConfigChange={NOOP}
  />
);

const NODE_TYPES = { symbol: Symbol };

// Its channels hold no data.
const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...symbolNode.REGISTRY, ...readout.REGISTRY },
  renderContext: canvasTest.record(),
  telemFactories: [TelemTest.createChannels().factory],
});

// The browsers can place an element one step of 1/64 px apart. The shift keeps the
// fractions that a drawing uses away from the edge between two tenths.
const round = (v: number, step = 0.1): number => {
  const steps = Math.round(1 / step);
  // Adding zero turns -0 into 0.
  return Math.round((v + 0.03) * steps) / steps + 0;
};

// A color computes to a different text in each browser and theme, so the record holds
// the name of the token it comes from.
const TOKENS = [
  "symbol-display",
  ...Array.from({ length: 12 }, (_, i) => `gray-l${i}`),
  "primary-z",
  "success-z",
  "warning-z",
  "error-z",
];

type Names = Map<string, string>;

const namesIn = (svg: Element): Names => {
  const probe = document.createElementNS("http://www.w3.org/2000/svg", "g");
  svg.appendChild(probe);
  const names: Names = new Map([["none", "none"]]);
  const add = (name: string, value: string): void => {
    probe.style.fill = value;
    const { fill } = getComputedStyle(probe);
    if (!names.has(fill)) names.set(fill, name);
  };
  for (const token of TOKENS) add(token, `var(--pluto-${token})`);
  add("medium", color.cssString(theme.legible(COLOR, LIGHT)));
  add("medium as stored", color.cssString(COLOR));
  add("ink", color.cssString(INK));
  probe.remove();
  return names;
};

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
  "href",
  "clip-path",
];

const attributes = (el: Element, names: string[]): string[] =>
  names
    .filter((name) => el.hasAttribute(name))
    .map((name) => `${name}=${el.getAttribute(name)}`);

// The transforms and clips from the root of the drawing down to the shape.
const placed = (el: Element, root: Element): string[] => {
  const own = attributes(el, ["transform", "clip-path"]);
  if (el === root || el.parentElement == null) return own;
  return [...placed(el.parentElement, root), ...own];
};

const paintOf = (el: Element, names: Names): string[] => {
  const s = getComputedStyle(el);
  const name = (paint: string): string => names.get(paint) ?? paint;
  const paint = [`fill ${name(s.fill)}`];
  if (s.fillOpacity !== "1") paint.push(`at ${s.fillOpacity}`);
  paint.push(`stroke ${name(s.stroke)}`);
  if (s.stroke !== "none") paint.push(s.strokeWidth, s.strokeLinecap, s.strokeLinejoin);
  if (s.strokeDasharray !== "none") paint.push(`dash ${s.strokeDasharray}`);
  if (s.vectorEffect !== "none") paint.push(s.vectorEffect);
  if (s.opacity !== "1") paint.push(`opacity ${s.opacity}`);
  if (s.display === "none" || s.visibility !== "visible") paint.push("hidden");
  if (el instanceof SVGTextElement) paint.push(s.fontSize, s.textAnchor);
  return paint;
};

const matrixOf = (svg: Element, origin: DOMRect): string => {
  const m = svg.querySelector<SVGGElement>(":scope > g")?.getScreenCTM();
  if (m == null) throw new Error("a drawing has no matrix");
  const turn = [m.a, m.b, m.c, m.d].map((v) => round(v));
  // The offset is the least exact measure: the browsers size the drawing first.
  const offset = [m.e - origin.left, m.f - origin.top].map((v) => round(v, 1));
  return [...turn, ...offset].join(" ");
};

const drawnOf = (node: Element): Drawn => {
  const svg = node.querySelector(".pluto-symbol__drawing");
  if (svg == null) throw new Error(`node ${node.getAttribute("data-id")} drew nothing`);
  const names = namesIn(svg);
  const origin = node.getBoundingClientRect();
  const handles = Array.from(node.querySelectorAll(".react-flow__handle"), (h) => {
    const { left, top, width, height } = h.getBoundingClientRect();
    const at = [left + width / 2 - origin.left, top + height / 2 - origin.top];
    return [
      h.getAttribute("data-handleid") ?? "",
      [h.getAttribute("data-handlepos"), ...at.map((v) => round(v))].join(" "),
    ] as const;
  });
  return {
    frame: {
      size: [origin.width, origin.height].map((v) => round(v)).join(" "),
      matrix: matrixOf(svg, origin),
      handles: Object.fromEntries(handles.sort(([a], [b]) => (a < b ? -1 : 1))),
    },
    shapes: Array.from(svg.querySelectorAll(SHAPES), (el) => ({
      geometry: [
        ...placed(el, svg),
        el.tagName,
        ...attributes(el, GEOMETRY),
        el.textContent,
      ]
        .join(" ")
        .trim(),
      paint: paintOf(el, names).join(" "),
    })),
  };
};

const text = ({ geometry, paint }: Shape): string => `${geometry} | ${paint}`;

const frameText = ({ size, matrix, handles }: Frame): string =>
  [size, matrix, ...Object.entries(handles).map((h) => h.join(": "))].join(" | ");

// An outline that a scale draws again differs by a hundredth between the browsers.
const coarseText = ({ geometry, paint }: Shape): string =>
  text({
    geometry: geometry.replace(/-?\d+\.\d+/g, (v) => String(round(Number(v)))),
    paint,
  });

const changes = (from: Shape[], to: Shape[], write = text): Changes => {
  const changed: Changes = {};
  for (const [i, shape] of to.entries())
    if (shape.geometry !== from[i]?.geometry) changed[i] = write(shape);
    else if (shape.paint !== from[i].paint) changed[i] = shape.paint;
  for (let i = to.length; i < from.length; i++) changed[i] = "gone";
  return changed;
};

const recordOf = (looks: Map<string, Drawn>): Recorded => {
  const plain = looks.get(PLAIN);
  const colored = looks.get(COLORED);
  if (plain == null || colored == null) throw new Error("a look did not draw");
  const recorded: Recorded = {
    ...plain.frame,
    shapes: plain.shapes.map(text),
    looks: {},
    places: {},
  };
  for (const [look, { frame, shapes }] of looks) {
    if (look === PLAIN) continue;
    if (look in PLACES) {
      recorded.places[look] = frameText(frame);
      const changed = changes(plain.shapes, shapes, coarseText);
      if (Object.keys(changed).length > 0) recorded.looks[look] = changed;
      continue;
    }
    const from = look === COLORED ? plain : colored;
    recorded.looks[look] = changes(from.shapes, shapes);
  }
  return recorded;
};

const draw = async (cases: Case[]): Promise<Record<string, Recorded>> => {
  const { container, unmount } = await renderThemed(
    <Wrapper>
      <div style={{ width: 800, height: 800 }}>
        <ReactFlow
          className={CSS.B("schematic")}
          nodes={cases.map((data, i) => ({
            id: i.toString(),
            type: "symbol",
            position: { x: 0, y: 0 },
            data,
          }))}
          nodeTypes={NODE_TYPES}
          defaultViewport={{ x: 0, y: 0, zoom: 1 }}
        />
      </div>
    </Wrapper>,
  );
  // React Flow hides a node until it has measured it.
  const nodes = await vi.waitUntil(
    () => {
      const found = Array.from(container.querySelectorAll(".react-flow__node"));
      const shown = found.filter((n) => getComputedStyle(n).visibility === "visible");
      return shown.length === cases.length ? found : null;
    },
    { timeout: 5000 },
  );
  const symbols = new Map<string, Map<string, Drawn>>();
  for (const node of nodes) {
    const { name, look } = cases[Number(node.getAttribute("data-id"))];
    if (!symbols.has(name)) symbols.set(name, new Map());
    symbols.get(name)?.set(look, drawnOf(node));
  }
  await unmount();
  return Object.fromEntries([...symbols].map(([name, l]) => [name, recordOf(l)]));
};

// A scene of many nodes draws slowly, so a large family draws in parts.
const PART_SIZE = 24;

const partsOf = (names: string[]): string[][] =>
  Array.from({ length: Math.ceil(names.length / PART_SIZE) }, (_, i) =>
    names.slice(i * PART_SIZE, (i + 1) * PART_SIZE),
  );

describe("Drawings", () => {
  describe.each(FAMILIES)("$key", ({ key, names }) => {
    const record: Record<string, Recorded> = {};

    it.each(partsOf(names).map((part) => ({ part, first: part[0] })))(
      "should draw the symbols from $first",
      async ({ part }) => {
        Object.assign(record, await draw(part.flatMap(casesOf)));
      },
    );

    it("should draw each symbol as recorded", async () => {
      // A part that failed or did not start must not shorten the record on an update.
      expect(Object.keys(record).sort(), "each part must draw first").toEqual(
        [...names].sort(),
      );
      const sorted = Object.fromEntries(
        Object.entries(record).sort(([a], [b]) => (a < b ? -1 : 1)),
      );
      await expect(`${JSON.stringify(sorted, null, 2)}\n`).toMatchFileSnapshot(
        `__snapshots__/drawings/${key}.json`,
      );
    });
  });
});
