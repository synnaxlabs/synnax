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

import { type project, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { deep, scheduler, uuid } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { commands } from "vitest/browser";

import { Errors } from "@/errors";
import { Schematic } from "@/schematic";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { backdrop } from "@/vis/backdrop/aether";
import { bandStrip } from "@/vis/bandStrip/aether";
import { diagram } from "@/vis/diagram/aether";
import { gauge } from "@/vis/gauge/aether";
import { level } from "@/vis/level/aether";
import { canvasTest } from "@/vis/render/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stateIndicator } from "@/vis/stateIndicator/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { symbolNode } from "@/vis/symbolNode/aether";
import { value } from "@/vis/value/aether";

type NewNode = NonNullable<schematic.New["nodes"]>[number];
type NewEdge = NonNullable<schematic.New["edges"]>[number];

const client = createTestClient();

// The files that a stable release exported, from the root of the package.
const RELEASED = "../core/pkg/service/schematic/testdata/released/v0.62.0";
const RELEASED_NAMES = [
  "equipment",
  "locked_groups",
  "readouts",
  "shared_points",
  "valve_panel_a",
];

// Text is up to 3 px wider on some systems, so it takes no room. A text sets its own
// size, which only an important rule replaces.
const NO_TEXT = ".react-flow__node * { font-size: 0 !important; }";

// More frames than any part takes to draw after the parts it waits for.
const FRAMES = 6;

const symbol = (
  key: string,
  name: string,
  x: number,
  y: number,
  config: Partial<schematic.SymbolNodeConfig> = {},
): NewNode => ({
  key,
  position: { x, y },
  config: { variant: "symbol", spec: { type: "builtin", name }, ...config },
});

const line = (
  key: string,
  [sourceNode, sourceParam]: [string, string],
  [targetNode, targetParam]: [string, string],
  config: Partial<schematic.EdgeConfig> = {},
): NewEdge => ({
  key,
  source: { node: sourceNode, param: sourceParam },
  target: { node: targetNode, param: targetParam },
  config: { variant: "pipe", ...config },
});

/** One line of each type, from the bottom of one valve to the side of a lower one. */
const LINE_TYPES: Pick<schematic.New, "nodes" | "edges"> = {
  nodes: schematic.EDGE_CONFIG_TYPES.flatMap((type, i) => [
    symbol(`${type} a`, "valve", 0, i * 100),
    symbol(`${type} b`, "valve", 300, i * 100 + 40, { orientation: "top" }),
  ]),
  edges: schematic.EDGE_CONFIG_TYPES.map((variant) =>
    line(variant, [`${variant} a`, "2"], [`${variant} b`, "1"], { variant }),
  ),
};

/** Each way that lines and symbols join: turns, nozzles, tees, groups, and walls. */
const JOINTS: Pick<schematic.New, "nodes" | "edges"> = {
  nodes: [
    ...(["left", "top", "right", "bottom"] as const).flatMap((orientation, i) => [
      symbol(orientation, "three_way_valve", i * 160, 0, { orientation }),
      symbol(`${orientation} mirrored`, "three_way_valve", i * 160, 120, {
        orientation,
        mirrored: true,
        scale: 1.5,
      }),
    ]),
    {
      key: "tank",
      position: { x: 0, y: 300 },
      config: {
        variant: "tank",
        dimensions: { width: 120, height: 180 },
        heads: "dished",
        supports: "legs",
        nozzles: {
          top: { edge: "top", at: 0.25 },
          side: { edge: "right", at: 0.8 },
          blind: { edge: "left", at: 0.5, blind: true },
        },
      },
    },
    {
      key: "jacket",
      position: { x: 0, y: 300 },
      config: {
        variant: "tank",
        dimensions: { width: 120, height: 180 },
        jacketCoverage: 60,
      },
    },
    symbol("feed", "valve", 300, 260),
    symbol("tee", "cross_junction", 260, 430),
    symbol("drain", "pump", 400, 425),
    symbol("bypass", "valve", 240, 560, { orientation: "top" }),
    {
      key: "group",
      position: { x: 560, y: 300 },
      config: {
        variant: "group_box",
        label: { hidden: true },
        padding: { top: 40, right: 20, bottom: 20, left: 20 },
      },
    },
    { ...symbol("member a", "ball_valve", 580, 320), parent: "group" },
    { ...symbol("member b", "ball_valve", 700, 400), parent: "group" },
    {
      key: "container",
      position: { x: 0, y: 700 },
      config: {
        variant: "group_box",
        wall: {
          kind: "sealed",
          outline: { type: "builtin", name: "outline_box" },
          dimensions: { width: 300, height: 200 },
        },
      },
    },
    { ...symbol("inside", "valve", 60, 780), parent: "container" },
    symbol("outside", "valve", 420, 860),
  ],
  edges: [
    line("nozzle", ["feed", "1"], ["tank", "top"]),
    line("to tee", ["tank", "side"], ["tee", "1"]),
    line("from tee", ["tee", "2"], ["drain", "1"]),
    line("branch", ["tee", "4"], ["bypass", "2"]),
    line("in group", ["member a", "2"], ["member b", "1"]),
    line("crossing", ["inside", "2"], ["outside", "1"]),
    line("wire", ["inside", "1"], ["outside", "2"], { variant: "electric" }),
    line("bent", ["feed", "2"], ["member a", "1"], {
      strokeWidth: 4,
      bends: [
        { x: 450, y: 279 },
        { x: 450, y: 230 },
        { x: 520, y: 230 },
        { x: 520, y: 339 },
      ],
    }),
  ],
};

interface Placed {
  box: string;
  handles: Record<string, string>;
}

interface Places {
  nodes: Record<string, Placed>;
  /** The zones that take the presses of each line. */
  lines: Record<string, string[]>;
  /** What the lines draw, and where the drawing sits. */
  drawing: { at: string; paths: string[] };
  marks: string[];
}

// The browsers can place an element one step of 1/64 px apart. The shift keeps the
// fractions that a drawing uses away from the edge between two tenths.
const round = (v: number): number => Math.round((v + 0.03) * 10) / 10;

const text = (...values: number[]): string => values.map(round).join(" ");

const attribute = (el: Element, name: string): string =>
  (el.getAttribute(name) ?? "").replace(/-?\d*\.?\d+(e-?\d+)?/g, (v) =>
    round(Number(v)).toString(),
  );

const all = (root: Element, selector: string): Element[] =>
  Array.from(root.querySelectorAll(selector));

const pathsIn = (root: Element, selector: string): string[] => [
  ...new Set(all(root, selector).map((path) => attribute(path, "d"))),
];

/**
 * placesOf returns where each part sits, in the units of the schematic, or null before
 * the schematic draws.
 */
const placesOf = (root: Element): Places | null => {
  const viewport = root.querySelector(".react-flow__viewport");
  const drawing = root.querySelector(".pluto-lines");
  if (viewport == null || drawing == null) return null;
  const view = viewport.getBoundingClientRect();
  const zoom = new DOMMatrix(getComputedStyle(viewport).transform).a;
  const box = (el: Element): string => {
    const { left, top, width, height } = el.getBoundingClientRect();
    return text(
      ...[left - view.left, top - view.top, width, height].map((v) => v / zoom),
    );
  };
  const id = (el: Element): string => el.getAttribute("data-id") ?? "";
  return {
    nodes: Object.fromEntries(
      all(root, ".react-flow__node").map((node) => [
        id(node),
        {
          box: box(node),
          handles: Object.fromEntries(
            all(node, ".react-flow__handle").map((h) => [
              h.getAttribute("data-handleid") ?? "",
              `${h.getAttribute("data-handlepos")} ${box(h)}`,
            ]),
          ),
        },
      ]),
    ),
    lines: Object.fromEntries(
      all(root, ".react-flow__edge").map((edge) => [id(edge), pathsIn(edge, "path")]),
    ),
    drawing: {
      at: box(drawing),
      paths: pathsIn(drawing, "g:not(.pluto-lines__mark) > path"),
    },
    marks: all(root, ".pluto-lines__mark").map(
      (mark) => `${mark.getAttribute("data-mark")} ${attribute(mark, "transform")}`,
    ),
  };
};

describe("Schematic places", () => {
  let parent: project.Key;

  beforeAll(async () => {
    const { key } = await client.projects.create({ name: `project_${uuid.create()}` });
    parent = key;
  });

  const draw = async (key: schematic.Key): Promise<Places> => {
    const Wrapper = await createAsyncSynnaxWrapper({
      client,
      controlled: true,
      additionalRegistry: {
        ...diagram.REGISTRY,
        ...backdrop.REGISTRY,
        ...symbolNode.REGISTRY,
        ...value.REGISTRY,
        ...bandStrip.REGISTRY,
        ...gauge.REGISTRY,
        ...level.REGISTRY,
        ...stateIndicator.REGISTRY,
        ...stringValue.REGISTRY,
        ...setpoint.REGISTRY,
      },
      renderContext: canvasTest.record(),
      telemFactories: [],
    });
    const { container, unmount } = await renderThemed(
      <Wrapper>
        <style>{NO_TEXT}</style>
        <div style={{ width: 1000, height: 800 }}>
          <Errors.SuspenseBoundary loading={null}>
            <Schematic.Suspended schematicKey={key}>
              <Schematic.Schematic
                editable
                visible
                onEditableChange={() => {}}
                viewportMode="zoom"
                onViewportModeChange={() => {}}
                selected={[]}
                onSelectionChange={() => {}}
                snap={{ disabled: true, mode: "partner" }}
                onSnapChange={() => {}}
              />
            </Schematic.Suspended>
          </Errors.SuspenseBoundary>
        </div>
      </Wrapper>,
    );
    // Lines draw after the symbols they join, and an old schematic gains its tees.
    let last: Places | null = null;
    const places = await vi.waitUntil(
      async () => {
        const { nodes, edges } = await client.schematics.retrieve({ key });
        // Each part waits for a frame to draw, and a busy machine draws few of them.
        for (let i = 0; i < FRAMES; i++) await scheduler.nextFrame();
        const drawn = placesOf(container);
        const settled = deep.equal(drawn, last);
        last = drawn;
        if (drawn == null || !settled) return null;
        const complete =
          Object.keys(drawn.nodes).length === nodes.length &&
          edges.every((edge) => (drawn.lines[edge.key] ?? []).length > 0);
        return complete ? drawn : null;
      },
      { timeout: 10000 },
    );
    await unmount();
    return places;
  };

  const expectRecorded = async (name: string, places: Places): Promise<void> =>
    await expect(`${JSON.stringify(places, null, 2)}\n`).toMatchFileSnapshot(
      `./__snapshots__/places/${name}.json`,
    );

  it.each(RELEASED_NAMES)(
    "should place the parts of the released %s as recorded",
    async (name) => {
      const file = await commands.readFile(`${RELEASED}/${name}.json`);
      const { key } = await client.imex.import(new Blob([file]), {
        encoding: "JSON",
        filename: `${name}.json`,
        parent: { type: "project", key: parent },
      });
      await expectRecorded(name, await draw(key));
    },
  );

  it.each([
    ["line_types", LINE_TYPES],
    ["joints", JOINTS],
  ])("should place the parts of %s as recorded", async (name, parts) => {
    const { key } = await client.schematics.create({ project: parent, name, ...parts });
    await expectRecorded(name, await draw(key));
  });
});
