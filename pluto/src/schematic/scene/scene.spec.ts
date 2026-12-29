// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, xy } from "@synnaxlabs/x";
import type { InternalNode } from "@xyflow/react";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { Node } from "@/schematic/node";
import { Scene } from "@/schematic/scene";

/** drawn returns a symbol 40 wide and high, with port 1 on its left and 2 on its
 * right. */
const drawn = (id: string, positionAbsolute: xy.XY): InternalNode => {
  const port = { y: 20, width: 0, height: 0 };
  const source = [
    { ...port, id: "1", x: 0, position: "left" },
    { ...port, id: "2", x: 40, position: "right" },
  ];
  const internals = { positionAbsolute, handleBounds: { source, target: [] } };
  return {
    id,
    measured: { width: 40, height: 40 },
    internals,
  } as unknown as InternalNode;
};

const valve = (input: object = {}): ElementConfig =>
  Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name: "valve" },
    ...input,
  });

const line = (key: string, config: object = {}): schematic.Edge =>
  schematic.edgeZ.parse({
    key,
    source: { node: "a", param: "2" },
    target: { node: "b", param: "1" },
    config: { variant: "pipe", ...config },
  });

const HANDS: Scene.CreateParams["lines"] = {
  draft: () => null,
  dragged: () => undefined,
  slid: () => undefined,
};

const create = (overrides: Partial<Scene.CreateParams> = {}): Scene.Scene =>
  Scene.create({
    nodes: new Map([
      ["a", drawn("a", xy.ZERO)],
      ["b", drawn("b", { x: 200, y: 0 })],
    ]),
    edges: [line("ab")],
    configs: new Map([
      ["a", valve()],
      ["b", valve()],
    ]),
    ends: undefined,
    occupied: new Map(),
    keepouts: new Map(),
    traces: new Map(),
    starts: new Map(),
    theme: Theming.themeZ.parse(Theming.SYNNAX_LIGHT),
    lines: HANDS,
    ...overrides,
  });

const tank = (input: object = {}): Partial<Scene.CreateParams> => ({
  configs: new Map([
    ["a", Node.createConfig({ variant: "tank", ...input })],
    ["b", valve()],
  ]),
  starts: new Map([["a", () => new Map([["2", { x: 46, y: 20 }]])]]),
});

const DRAFT: Edge.Lines.Draft = {
  source: { node: "a", handle: { position: { x: 40, y: 20 }, orientation: "right" } },
  bends: [{ x: 90, y: 20 }],
  target: null,
  invalid: false,
};

const drafting = (draft: Partial<Edge.Lines.Draft> = {}) => ({
  ...HANDS,
  draft: () => ({ ...DRAFT, ...draft }),
});

describe("Scene.create", () => {
  it("should place each symbol where the diagram draws it, with its keepouts", () => {
    const name = box.construct({ x: 0, y: 44 }, { width: 40, height: 10 });
    const { bodies } = create({
      keepouts: new Map([["b", [{ box: name, drawing: false }]]]),
    });
    const at = { x: 200, y: 0 };
    expect(bodies.get("b")).toMatchObject({
      box: box.construct(at, { width: 40, height: 40 }),
      routing: "around",
      keepouts: [{ box: box.translate(name, at), drawing: false }],
    });
  });

  it("should tell which symbols a pipe runs on through", () => {
    const check = valve({ spec: { type: "builtin", name: "check_valve" } });
    const { bodies } = create({
      configs: new Map([
        ["a", valve()],
        ["b", check],
      ]),
    });
    expect(bodies.get("a")?.inline).toBe(false);
    expect(bodies.get("b")?.inline).toBe(true);
  });

  it("should join a line to the ports of its symbols", () => {
    const [pipe] = create().pipes;
    expect(pipe.source.handle).toEqual({
      position: { x: 40, y: 20 },
      orientation: "right",
    });
    expect(pipe.target.handle).toEqual({
      position: { x: 200, y: 20 },
      orientation: "left",
    });
  });

  it.each([
    ["symbol", { source: { node: "gone", param: "2" } }],
    ["port", { target: { node: "b", param: "9" } }],
  ])("should leave out a line whose %s is not drawn", (_, end) => {
    expect(create({ edges: [{ ...line("ab"), ...end }] }).pipes).toEqual([]);
  });

  it("should take the path and the label places that a person drags", () => {
    const bends = [{ x: 100, y: 60 }];
    const positions = [
      { part: 0, at: 0.25 },
    ] as unknown as schematic.EdgeLabelPosition[];
    const edges = [{ ...line("ab"), name: "Feed" }];
    const [pipe] = create({
      edges,
      lines: { ...HANDS, dragged: () => bends, slid: () => positions },
    }).pipes;
    expect(pipe.bends).toBe(bends);
    expect(pipe.label).toMatchObject({ text: "Feed", positions });
  });

  describe("ends", () => {
    it.each<[string, Partial<Scene.CreateParams>, object]>([
      ["nothing without a look", {}, { fitting: undefined }],
      ["the look of the schematic", { ends: "welded" }, { fitting: "welded" }],
      ["a ring at a drawn flange", { ends: "flanged" }, { fitting: "mate" }],
      [
        "the look of the symbol first",
        {
          ends: "welded",
          configs: new Map([
            ["a", valve({ ends: "compression" })],
            ["b", valve()],
          ]),
        },
        { fitting: "compression" },
      ],
      ["the face of a tank", tank(), { face: { x: 46, y: 20 }, overlap: undefined }],
      [
        "a sealed seam at a live tank",
        tank({ channel: 12 }),
        { face: { x: 46, y: 20 }, overlap: 0.5 },
      ],
      [
        "a look that starts at the face of a tank",
        tank({ ends: "welded" }),
        { face: { x: 46, y: 20 }, start: { x: 46, y: 20 }, fitting: "welded" },
      ],
    ])("should draw %s", (_, params, end) => {
      expect(create(params).pipes[0].source).toMatchObject(end);
    });

    it("should run a jacketed line on into a tank", () => {
      const edges = [line("ab", { variant: "jacketed" })];
      expect(create({ ...tank(), edges }).pipes[0].source).not.toHaveProperty("face");
    });
  });

  describe("a line that a person draws", () => {
    it("should end at a free point until it reaches a port", () => {
      const { bodies, pipes } = create({ lines: drafting() });
      const draft = pipes.at(-1)!;
      expect(draft).toMatchObject({ key: Edge.Lines.DRAFT, unfinished: true });
      expect(bodies.get(draft.target.node)).toMatchObject({
        routing: "free",
        box: box.construct({ x: 90, y: 20 }, { width: 0, height: 0 }),
      });
    });

    it("should not draw before its first corner", () => {
      expect(create({ lines: drafting({ bends: [] }) }).pipes).toHaveLength(1);
    });

    it("should give a branch a body at the point where it leaves its pipe", () => {
      const source = { ...DRAFT.source, node: "tap" };
      const { bodies } = create({ lines: drafting({ source }) });
      expect(box.topLeft(bodies.get("tap")!.box)).toEqual({ x: 40, y: 20 });
    });

    it.each(["replaces", "branches"] as const)(
      "should look like the pipe it %s",
      (kin) => {
        const edges = [line("ab", { variant: "hose", strokeWidth: 4 })];
        const { pipes } = create({ edges, lines: drafting({ [kin]: "ab" }) });
        expect(pipes[1]).toMatchObject({ draw: "hose", strokeWidth: 4 });
        expect(pipes[0].replaced).toBe(kin === "replaces");
      },
    );
  });
});
