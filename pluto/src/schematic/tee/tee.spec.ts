// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { tee } from "@/schematic/tee";
import type { Diagram } from "@/vis/diagram";

const at = (x: number, y: number): xy.XY => ({ x, y });

/** AWAY is how far out a tee joins a pipe at a handle in use: one major grid step. */
const AWAY = 24;

const pipe = (bends: xy.XY[] = []): schematic.Edge => ({
  key: "p",
  source: { node: "a", param: "2" },
  target: { node: "b", param: "1" },
  zIndex: 0,
  name: "",
  config: { ...Edge.REGISTRY.pipe.defaultConfig(), bends },
});

/** labeled gives a pipe the label N2 with copies at positions, on one side. */
const labeled = (
  e: schematic.Edge,
  positions: number[],
  text = "N2",
  below = false,
): schematic.Edge => ({
  ...e,
  config: {
    ...e.config,
    label: {
      text,
      hidden: false,
      textStyle: { type: "fixed", size: 12, weight: 400 },
      positions: positions.map((along) => ({ along, below })),
    },
  },
});

const copiesOf = (a: schematic.Action | undefined): schematic.EdgeLabelPosition[] =>
  a?.type === "add_edge" ? a.addEdge.edge.config.label.positions : [];

/** positionsOf returns where the label copies of the pipe an action adds sit. */
const positionsOf = (a: schematic.Action | undefined): number[] =>
  copiesOf(a).map((p) => p.along);

/** sidesOf returns which side of its pipe each label copy an action adds sits on. */
const sidesOf = (a: schematic.Action | undefined): boolean[] =>
  copiesOf(a).map((p) => p.below);

/** L is a pipe that runs right from (0, 0) to (100, 0), then down to (100, 100). */
const L = [at(0, 0), at(100, 0), at(100, 100)];

const tap = (on: Partial<tee.Tap> = {}): tee.Tap => ({
  pipe: pipe(),
  points: L,
  part: 0,
  at: at(50, 0),
  ...on,
});

describe("tee", () => {
  describe("touch", () => {
    it("should find the nearest point on a straight part within reach", () => {
      expect(
        tee.touch({ pipe: pipe(), points: L, cursor: at(40, 5), reach: 8, margin: 14 }),
      ).toMatchObject({ part: 0, at: at(40, 0) });
      expect(
        tee.touch({
          pipe: pipe(),
          points: L,
          cursor: at(96, 60),
          reach: 8,
          margin: 14,
        }),
      ).toMatchObject({ part: 1, at: at(100, 60) });
    });

    it("should keep a tap a margin away from each corner", () => {
      expect(
        tee.touch({ pipe: pipe(), points: L, cursor: at(90, 3), reach: 8, margin: 14 }),
      ).toMatchObject({ part: 0, at: at(86, 0) });
    });

    it("should find nothing out of reach", () => {
      expect(
        tee.touch({
          pipe: pipe(),
          points: L,
          cursor: at(40, 20),
          reach: 8,
          margin: 14,
        }),
      ).toBeNull();
    });
  });

  describe("nearest", () => {
    const elbow = {
      lines: [{ key: "p", points: L, draw: "tube" as const, width: 10 }],
      pipes: [pipe()],
      source: { position: at(100, -100), orientation: "bottom" },
      cursor: at(100, 0),
      reach: 1,
      margin: 14,
    } satisfies tee.NearestParams;

    it.each([at(100, 0), at(97.5, 2.5), at(95, -1), at(89, 4)])(
      "should find the open elbow at $x,$y even at high zoom",
      (cursor) => {
        expect(tee.nearest({ ...elbow, cursor })).toMatchObject({
          at: L[1],
          part: 0,
          elbow: "top",
        });
      },
    );

    it("should require room, a free side and a square bend on a tube", () => {
      for (const source of [
        { position: at(0, 0), orientation: "right" },
        { position: at(100, -8), orientation: "bottom" },
        { position: at(100, 80), orientation: "bottom" },
      ] as const)
        expect(tee.nearest({ ...elbow, source })).toBeNull();
      for (const points of [
        [at(95, 0), ...L.slice(1)],
        [at(0, 4), ...L.slice(1)],
      ])
        expect(
          tee.nearest({ ...elbow, lines: [{ ...elbow.lines[0], points }] }),
        ).toBeNull();
      expect(tee.nearest({ ...elbow, source: undefined })).toBeNull();
      expect(
        tee.nearest({ ...elbow, lines: [{ ...elbow.lines[0], draw: {} }] }),
      ).toBeNull();
      expect(tee.nearest({ ...elbow, cursor: at(107, -6) })).toBeNull();
    });

    it("should favor a closer straight pipe at a crossing in either order", () => {
      const other = { key: "q", points: [at(0, -3), at(200, -3)] };
      const lines = [other, ...elbow.lines];
      const pipes = [pipe(), { ...pipe(), key: "q" }];
      for (const order of [lines, lines.toReversed()])
        expect(
          tee.nearest({ ...elbow, lines: order, pipes, cursor: at(100, -3) }),
        ).toMatchObject({ pipe: { key: "q" }, at: at(100, -3) });
    });

    it("should keep the remaining bends and label copies on both sides of the elbow", () => {
      const atBend = tee.tee(
        tap({
          points: [at(0, 40), ...L, at(150, 100)],
          pipe: labeled(pipe(L), [0.1, 0.9]),
          at: L[1],
          part: 1,
          elbow: "top",
        }),
        "top",
      );
      const halves = atBend.actions.flatMap((a) =>
        a.type === "add_edge" ? [a.addEdge.edge.config] : [],
      );
      expect(halves.map((h) => h.bends)).toEqual([[L[0]], [L[2]]]);
      expect(halves.map((h) => h.label.positions.length)).toEqual([1, 1]);
    });

    const near = { key: "q", points: [at(0, 4), at(100, 4)] };

    it("should find the tap on the nearest line", () => {
      const q = { ...pipe(), key: "q" };
      expect(
        tee.nearest({
          lines: [{ key: "p", points: L }, near],
          pipes: [pipe(), q],
          cursor: at(40, 5),
          reach: 8,
          margin: 14,
        }),
      ).toMatchObject({ pipe: { key: "q" }, at: at(40, 4) });
    });

    it("should leave out the line of a pipe the cursor may not join", () => {
      expect(
        tee.nearest({
          lines: [{ key: "p", points: L }, near],
          pipes: [pipe()],
          cursor: at(40, 5),
          reach: 8,
          margin: 14,
        }),
      ).toMatchObject({ pipe: { key: "p" }, at: at(40, 0) });
    });
  });

  describe("side", () => {
    it("should name the side of the part that a point lies on", () => {
      expect(tee.side(tap(), at(10, -30))).toBe("top");
      expect(tee.side(tap(), at(10, 30))).toBe("bottom");
      expect(tee.side(tap({ part: 1, at: at(100, 50) }), at(130, 0))).toBe("right");
    });

    it("should name no side for a point on the line of the part", () => {
      expect(tee.side(tap(), at(-20, 0))).toBeNull();
    });
  });

  describe("approach", () => {
    const join = (from: xy.XY, heading: xy.XY, leaving = false) =>
      tee.approach({ tap: tap(), from, heading, leaving, stub: 14, pull: 8 });

    it("should turn once to meet the pipe square", () => {
      expect(join(at(0, -60), at(1, 0))?.path).toEqual([at(50, -60), at(50, 0)]);
    });

    it("should meet the pipe straight when from lines up with the tap", () => {
      expect(join(at(45, -60), at(0, 1))).toEqual({
        tap: tap({ at: at(45, 0) }),
        path: [at(45, 0)],
      });
    });

    it("should jog through the middle when heading toward the pipe", () => {
      expect(join(at(0, -60), at(0, 1))?.path).toEqual([
        at(0, -30),
        at(50, -30),
        at(50, 0),
      ]);
    });

    it("should let the router place a small step at an elbow", () => {
      const elbow = (offset: number) =>
        tee.approach({
          tap: tap({ at: L[1], elbow: "top" }),
          from: at(100 + offset, -60),
          heading: at(0, 1),
          leaving: true,
          stub: 14,
          pull: 8,
        })?.path;
      expect(elbow(11)).toEqual([L[1]]);
      expect(elbow(12)).toEqual([at(112, -30), at(100, -30), L[1]]);
    });

    it("should leave a handle a stub out before it turns back", () => {
      expect(join(at(80, -60), at(1, 0), true)?.path).toEqual([
        at(94, -60),
        at(94, -30),
        at(50, -30),
        at(50, 0),
      ]);
    });

    it("should give up when from lies on the line of the pipe", () => {
      expect(join(at(-20, 0), at(1, 0))).toBeNull();
    });
  });

  describe("tee", () => {
    it("should split a pipe through a junction centered on the tap", () => {
      const { actions, end } = tee.tee(tap(), "bottom");
      expect(end.param).toBe("3");
      expect(actions).toHaveLength(4);
      expect(actions[0]).toMatchObject({
        setNode: { node: { key: end.node, position: at(34, -16) } },
      });
      expect(actions[1]).toEqual(schematic.removeEdge({ key: "p" }));
      expect(actions[2]).toMatchObject({
        addEdge: {
          edge: {
            key: "p",
            source: { node: "a", param: "2" },
            target: { node: end.node, param: "1" },
          },
        },
      });
      expect(actions[3]).toMatchObject({
        addEdge: {
          edge: {
            source: { node: end.node, param: "2" },
            target: { node: "b", param: "1" },
          },
        },
      });
    });

    it("should join each pipe to the port on the side it leaves toward", () => {
      const { actions, end } = tee.tee(tap({ part: 1, at: at(100, 50) }), "left");
      expect(end.param).toBe("1");
      expect(actions[2]).toMatchObject({
        addEdge: { edge: { target: { node: end.node, param: "4" } } },
      });
      expect(actions[3]).toMatchObject({
        addEdge: { edge: { source: { node: end.node, param: "3" } } },
      });
    });

    it("should keep a routed pipe routed on both halves", () => {
      const [, , head, rest] = tee.tee(tap(), "bottom").actions;
      expect(head).toMatchObject({ addEdge: { edge: { config: { bends: [] } } } });
      expect(rest).toMatchObject({ addEdge: { edge: { config: { bends: [] } } } });
    });

    it("should keep the corners of a drawn pipe on the half that holds them", () => {
      const [, , head, rest] = tee.tee(
        tap({ pipe: pipe([at(100, 0)]) }),
        "bottom",
      ).actions;
      expect(head).toMatchObject({ addEdge: { edge: { config: { bends: [] } } } });
      expect(rest).toMatchObject({
        addEdge: { edge: { config: { bends: [at(100, 0)] } } },
      });
    });

    it("should keep the label on both halves, each with the copies on it", () => {
      const [, , head, rest] = tee.tee(
        tap({ pipe: labeled(pipe(), [0.1, 0.75]) }),
        "bottom",
      ).actions;
      expect(head).toMatchObject({
        addEdge: { edge: { config: { label: { text: "N2" } } } },
      });
      expect(rest).toMatchObject({
        addEdge: { edge: { config: { label: { text: "N2" } } } },
      });
      expect(positionsOf(head)).toEqual([0.4]);
      expect(positionsOf(rest)).toHaveLength(1);
      expect(positionsOf(rest)[0]).toBeCloseTo(2 / 3);
    });

    it("should keep the name and draw order on both halves", () => {
      const named = { ...pipe(), name: "LOX feed", zIndex: 7 };
      const [, , head, rest] = tee.tee(tap({ pipe: named }), "bottom").actions;
      expect(head).toMatchObject({
        addEdge: { edge: { name: "LOX feed", zIndex: 7 } },
      });
      expect(rest).toMatchObject({
        addEdge: { edge: { name: "LOX feed", zIndex: 7 } },
      });
    });

    it("should keep each label copy on its side", () => {
      const [, , head, rest] = tee.tee(
        tap({ pipe: labeled(pipe(), [0.1, 0.75], "N2", true) }),
        "bottom",
      ).actions;
      expect(sidesOf(head)).toEqual([true]);
      expect(sidesOf(rest)).toEqual([true]);
    });

    it("should give the junction and both halves the keys asked for, and the parent", () => {
      const { actions, end } = tee.tee(tap(), "bottom", {
        keys: { node: "j", head: "h", tail: "t" },
        parent: "g",
      });
      expect(end).toEqual({ node: "j", param: "3" });
      expect(actions[0]).toMatchObject({
        setNode: { node: { key: "j", parent: "g" } },
      });
      expect(actions[2]).toMatchObject({
        addEdge: { edge: { key: "h", target: { node: "j", param: "1" } } },
      });
      expect(actions[3]).toMatchObject({
        addEdge: { edge: { key: "t", source: { node: "j", param: "2" } } },
      });
    });
  });

  describe("away", () => {
    it("should tap a pipe AWAY out from the handle that holds either end", () => {
      const p = pipe();
      const source = { pipe: p, points: L, margin: 14 };
      expect(tee.away({ ...source, from: p.source, position: at(0, 0) })?.at).toEqual(
        at(AWAY, 0),
      );
      expect(
        tee.away({ ...source, from: p.target, position: at(100, 100) })?.at,
      ).toEqual(at(100, 100 - AWAY));
    });

    it("should count AWAY from the handle, not from where the line ends under it", () => {
      const p = pipe();
      const under = [at(-4, 0), ...L.slice(1)];
      expect(
        tee.away({
          pipe: p,
          points: under,
          from: p.source,
          position: at(0, 0),
          margin: 14,
        })?.at,
      ).toEqual(at(AWAY, 0));
    });

    it("should find nothing when no straight part can hold a tee", () => {
      const p = pipe();
      const short = [at(0, 0), at(20, 0), at(20, 20)];
      expect(
        tee.away({
          pipe: p,
          points: short,
          from: p.source,
          position: at(0, 0),
          margin: 14,
        }),
      ).toBeNull();
    });
  });

  describe("heal", () => {
    const node = (key: string, variant: Node.Variant = "tank"): schematic.Node => ({
      key,
      position: at(0, 0),
      zIndex: 0,
      locked: false,
      name: "",
      config: Node.createConfig({ variant }),
    });
    const edge = (
      key: string,
      source: schematic.Handle,
      target: schematic.Handle,
      bends: xy.XY[] = [],
    ): schematic.Edge => ({
      key,
      source,
      target,
      zIndex: 0,
      name: "",
      config: { ...Edge.REGISTRY.pipe.defaultConfig(), bends },
    });
    const J: schematic.Node = {
      key: "j",
      position: at(84, -16),
      zIndex: 0,
      locked: false,
      name: "",
      config: Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "cross_junction" },
      }),
    };
    const current = (edges: schematic.Edge[]): schematic.Schematic => ({
      key: "s",
      handle: "s",
      name: "s",
      nodes: [node("a"), node("b"), node("c"), J],
      edges,
    });
    const head = edge("p", { node: "a", param: "2" }, { node: "j", param: "1" });
    const rest = edge("q", { node: "j", param: "2" }, { node: "b", param: "1" });
    const branch = edge("r", { node: "c", param: "2" }, { node: "j", param: "3" });
    const remove = schematic.removeEdge({ key: "r" });

    it("should join the two pipes a junction holds alone into one", () => {
      expect(tee.heal(current([head, rest, branch]), [remove])).toEqual([
        remove,
        schematic.removeEdge({ key: "p" }),
        schematic.removeEdge({ key: "q" }),
        schematic.removeNode({ key: "j" }),
        schematic.addEdge({
          edge: { ...head, target: { node: "b", param: "1" } },
        }),
      ]);
    });

    const flowing = (e: schematic.Edge, key = 9): schematic.Edge => ({
      ...e,
      config: {
        ...e.config,
        states: [
          schematic.stateBindingZ.parse({
            key: "flow",
            source: { type: "channel", key },
          }),
        ],
      },
    });

    it("joins a continuous bound line without losing or reversing its flow", () => {
      const a = flowing(head);
      const pipes = [flowing(rest), a, branch];
      expect(tee.vanishes(pipes, "j", "r")).toBe(true);
      expect(tee.heal(current(pipes), [remove]).at(-1)).toEqual(
        schematic.addEdge({ edge: { ...a, target: rest.target } }),
      );
    });

    it.each([
      ["another channel", flowing(rest, 10)],
      ["no channel", rest],
      [
        "a reversed rate",
        flowing({ ...rest, source: rest.target, target: rest.source }),
      ],
      [
        "a different timeout",
        flowing({ ...rest, config: { ...rest.config, stalenessTimeout: 7e9 } }),
      ],
    ] as const)("retains the junction when the next pipe has %s", (_, other) => {
      const pipes = [flowing(head), other, branch];
      expect(tee.vanishes(pipes, "j", "r")).toBe(false);
      expect(tee.heal(current(pipes), [remove])).toEqual([remove]);
    });

    it("should run a joined drawn pipe through the center of the junction", () => {
      const drawn = { ...rest, config: { ...rest.config, bends: [at(160, 0)] } };
      const flipped = edge("p", { node: "j", param: "1" }, { node: "a", param: "2" }, [
        at(40, 60),
      ]);
      const [, , , , added] = tee.heal(current([flipped, drawn, branch]), [remove]);
      expect(added).toMatchObject({
        addEdge: {
          edge: {
            key: "p",
            source: { node: "a", param: "2" },
            target: { node: "b", param: "1" },
            config: { bends: [at(40, 60), at(100, 0), at(160, 0)] },
          },
        },
      });
    });

    it("should join the label copies of both pipes", () => {
      const [, , , , added] = tee.heal(
        current([labeled(head, [0.5]), labeled(rest, [0.5]), branch]),
        [remove],
      );
      expect(positionsOf(added)).toEqual([0.25, 0.75]);
    });

    it("should keep each joined label copy on its side", () => {
      const [, , , , added] = tee.heal(
        current([labeled(head, [0.5], "N2", true), labeled(rest, [0.5]), branch]),
        [remove],
      );
      expect(sidesOf(added)).toEqual([true, false]);
    });

    it("should join the label copies of two pipes with one name", () => {
      const named = (e: schematic.Edge, name: string): schematic.Edge => ({
        ...labeled(e, [0.5], ""),
        name,
      });
      const healed = (other: string): schematic.Action | undefined =>
        tee.heal(current([named(head, "LOX"), named(rest, other), branch]), [
          remove,
        ])[4];
      expect(healed("LOX")).toMatchObject({ addEdge: { edge: { name: "LOX" } } });
      expect(positionsOf(healed("LOX"))).toEqual([0.25, 0.75]);
      expect(positionsOf(healed("Vent"))).toEqual([0.25]);
    });

    it("should drop the copies of a pipe whose label differs", () => {
      const [, , , , added] = tee.heal(
        current([labeled(head, [0.5]), labeled(rest, [0.5], "He"), branch]),
        [remove],
      );
      expect(added).toMatchObject({
        addEdge: { edge: { config: { label: { text: "N2" } } } },
      });
      expect(positionsOf(added)).toEqual([0.25]);
    });

    // withTee returns the schematic with the junction drawn as the built-in tee name.
    const withTee = (name: string, edges: schematic.Edge[]): schematic.Schematic => {
      const state = current(edges);
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name },
      });
      return {
        ...state,
        nodes: state.nodes.map((n) => (n.key === "j" ? { ...J, config } : n)),
      };
    };

    it("should keep a block tee and its pipes when one of its three pipes goes", () => {
      expect(tee.heal(withTee("block_tee", [head, rest, branch]), [remove])).toEqual([
        remove,
      ]);
    });

    it("should remove a block tee when its last pipe goes", () => {
      expect(tee.heal(withTee("block_tee", [branch]), [remove])).toEqual([
        remove,
        schematic.removeNode({ key: "j" }),
      ]);
    });

    it("should join the two pipes left at an olet tee, as at a T", () => {
      expect(tee.heal(withTee("olet_tee", [head, rest, branch]), [remove])).toEqual(
        tee.heal(current([head, rest, branch]), [remove]),
      );
    });

    it("should leave a junction that still holds three pipes", () => {
      const other = edge("s", { node: "c", param: "1" }, { node: "j", param: "4" });
      const actions = [schematic.removeEdge({ key: "s" })];
      expect(tee.heal(current([head, rest, branch, other]), actions)).toEqual(actions);
    });

    it("should keep a junction that holds two kinds of pipe", () => {
      const hose = { ...rest, config: Edge.REGISTRY.hose.defaultConfig() };
      expect(tee.heal(current([head, hose, branch]), [remove])).toEqual([remove]);
    });

    it("should keep a junction whose two pipes lead to one symbol", () => {
      const back = edge("q", { node: "j", param: "2" }, { node: "a", param: "1" });
      expect(tee.heal(current([head, back, branch]), [remove])).toEqual([remove]);
    });

    it("should keep a junction when a pipe's far end moves", () => {
      const moved = { ...rest, target: { node: "c", param: "1" } };
      const actions = [
        schematic.removeEdge({ key: "q" }),
        schematic.addEdge({ edge: moved }),
      ];
      expect(tee.heal(current([head, rest]), actions)).toEqual(actions);
    });

    it("should remove a junction that holds no pipes", () => {
      const actions = [schematic.removeEdge({ key: "r" })];
      expect(tee.heal(current([branch]), actions)).toEqual([
        ...actions,
        schematic.removeNode({ key: "j" }),
      ]);
    });

    it("should leave a pipe redrawn in the same batch alone", () => {
      const actions = [remove, schematic.addEdge({ edge: branch })];
      expect(tee.heal(current([head, rest, branch]), actions)).toEqual(actions);
    });

    describe("vanishes", () => {
      it("should be true when the junction keeps two pipes of one kind", () => {
        expect(tee.vanishes([head, rest, branch], "j", "r")).toBe(true);
      });

      it("should be false for a block tee that keeps two pipes", () => {
        expect(tee.vanishes([head, rest, branch], "j", "r", false)).toBe(false);
        expect(tee.vanishes([branch], "j", "r", false)).toBe(true);
      });

      it("should be true when the junction keeps no pipe", () => {
        expect(tee.vanishes([branch], "j", "r")).toBe(true);
      });

      it("should be false when the junction keeps three pipes", () => {
        const fourth = edge("s", { node: "c", param: "1" }, { node: "j", param: "4" });
        expect(tee.vanishes([head, rest, branch, fourth], "j", "r")).toBe(false);
      });

      it("should be false when the two pipes it keeps differ in kind", () => {
        const signal: schematic.Edge = {
          ...rest,
          config: { ...Edge.REGISTRY.electric.defaultConfig() },
        };
        expect(tee.vanishes([head, signal, branch], "j", "r")).toBe(false);
      });
    });

    describe("a removed symbol", () => {
      const doc = (edges: schematic.Edge[]): schematic.Schematic => ({
        key: "s",
        handle: "s",
        name: "s",
        nodes: [node("a"), node("b"), node("c"), node("v"), node("w"), J],
        edges,
      });
      const into = edge("p", { node: "a", param: "2" }, { node: "v", param: "1" });
      const out = edge("q", { node: "v", param: "2" }, { node: "b", param: "1" });
      const removeV = schematic.removeNode({ key: "v" });
      const joined = schematic.addEdge({
        edge: { ...into, target: { node: "b", param: "1" } },
      });

      it("should join the two pipes it holds into one", () => {
        expect(tee.heal(doc([into, out]), [removeV])).toEqual([removeV, joined]);
      });

      it("should run a joined drawn pipe straight from corner to corner", () => {
        const drawnIn = { ...into, config: { ...into.config, bends: [at(20, -40)] } };
        const drawnOut = { ...out, config: { ...out.config, bends: [at(80, 40)] } };
        const [, added] = tee.heal(doc([drawnIn, drawnOut]), [removeV]);
        expect(added).toMatchObject({
          addEdge: { edge: { key: "p", config: { bends: [at(20, -40), at(80, 40)] } } },
        });
      });

      it("should take its pipes with it when it holds one or three", () => {
        const third = edge("r", { node: "c", param: "2" }, { node: "v", param: "3" });
        expect(tee.heal(doc([into, out, third]), [removeV])).toEqual([removeV]);
        expect(tee.heal(doc([into]), [removeV])).toEqual([removeV]);
      });

      it("should keep pipes of two kinds apart", () => {
        const wire = { ...out, config: Edge.REGISTRY.electric.defaultConfig() };
        expect(tee.heal(doc([into, wire]), [removeV])).toEqual([removeV]);
      });

      it("should preserve the reading and direction of a flow", () => {
        const a = flowing(into);
        const b = flowing(out);
        expect(tee.heal(doc([a, b]), [removeV])).toEqual([
          removeV,
          schematic.addEdge({ edge: { ...a, target: b.target } }),
        ]);
        const reversed = { ...b, source: b.target, target: b.source };
        expect(tee.heal(doc([a, reversed]), [removeV])).toEqual([removeV]);
        expect(tee.heal(doc([a, flowing(out, 10)]), [removeV])).toEqual([removeV]);
      });

      it("should leave out of the join a pipe that the batch removes", () => {
        const actions = [removeV, schematic.removeEdge({ key: "q" })];
        expect(tee.heal(doc([into, out]), actions)).toEqual(actions);
      });

      it("should join through two removed symbols in a row", () => {
        const mid = edge("m", { node: "v", param: "2" }, { node: "w", param: "1" });
        const last = edge("q", { node: "w", param: "2" }, { node: "b", param: "1" });
        const actions = [removeV, schematic.removeNode({ key: "w" })];
        expect(tee.heal(doc([into, mid, last]), actions)).toEqual([...actions, joined]);
      });

      describe("a line part", () => {
        const part = (name: string): schematic.Node => ({
          ...node("v"),
          config: Node.createConfig({
            variant: "symbol",
            spec: { type: "builtin", name },
          }),
        });
        const withPart = (
          name: string,
          edges: schematic.Edge[],
        ): schematic.Schematic => ({
          ...doc(edges),
          nodes: [node("a"), node("b"), node("c"), part(name), J],
        });

        it("should join the two pipes it holds into one", () => {
          expect(tee.heal(withPart("filter", [into, out]), [removeV])).toEqual([
            removeV,
            joined,
          ]);
        });

        it("should stay when its last pipe goes", () => {
          const actions = [schematic.removeEdge({ key: "p" })];
          expect(tee.heal(withPart("cap", [into]), actions)).toEqual(actions);
        });

        it("should stay when two of its three pipes are left", () => {
          const third = edge("r", { node: "c", param: "2" }, { node: "v", param: "3" });
          const actions = [schematic.removeEdge({ key: "r" })];
          expect(
            tee.heal(withPart("flow_straightener", [into, out, third]), actions),
          ).toEqual(actions);
        });
      });

      it("should heal a junction that its pipe ran to", () => {
        const toJ = edge("r", { node: "v", param: "2" }, { node: "j", param: "3" });
        expect(tee.heal(doc([head, rest, toJ]), [removeV])).toEqual([
          removeV,
          schematic.removeEdge({ key: "p" }),
          schematic.removeEdge({ key: "q" }),
          schematic.removeNode({ key: "j" }),
          schematic.addEdge({ edge: { ...head, target: { node: "b", param: "1" } } }),
        ]);
      });
    });
  });

  describe("splice", () => {
    /** VALVE is a 20 by 10 symbol at (40, -5), with ports on its left and right. */
    const VALVE: tee.Inline = {
      key: "v",
      position: at(40, -5),
      ports: [
        { param: "1", position: at(40, 0), orientation: "left" },
        { param: "2", position: at(60, 0), orientation: "right" },
      ],
    };
    const turned: tee.Inline = {
      ...VALVE,
      ports: [
        { param: "1", position: at(50, -10), orientation: "top" },
        { param: "2", position: at(50, 10), orientation: "bottom" },
      ],
    };

    it("should name the axis an inline symbol runs along", () => {
      expect(tee.axisOf(VALVE)).toBe("x");
      expect(tee.axisOf(turned)).toBe("y");
      expect(tee.axisOf({ ...VALVE, ports: VALVE.ports.slice(1) })).toBeNull();
    });

    it("should run a pipe through a symbol from its first port to its second", () => {
      const actions = tee.splice(tap(), VALVE, false);
      expect(actions).toHaveLength(4);
      expect(actions?.[0]).toEqual(
        schematic.setNodePosition({ key: "v", position: at(40, -5) }),
      );
      expect(actions?.[1]).toEqual(schematic.removeEdge({ key: "p" }));
      expect(actions?.[2]).toMatchObject({
        addEdge: {
          edge: { key: "p", source: { node: "a" }, target: { node: "v", param: "1" } },
        },
      });
      expect(actions?.[3]).toMatchObject({
        addEdge: {
          edge: {
            source: { node: "v", param: "2" },
            target: { node: "b", param: "1" },
          },
        },
      });
    });

    it("should move the symbol square onto the part and center it on the tap", () => {
      const off = {
        ...VALVE,
        ports: VALVE.ports.map((p) => ({
          ...p,
          position: xy.translate(p.position, at(0, 3)),
        })),
      };
      expect(tee.splice(tap({ at: at(30, 0) }), off, true)?.[0]).toEqual(
        schematic.setNodePosition({ key: "v", position: at(20, -8) }),
      );
    });

    it("should give each half the label copies nearer it", () => {
      const actions = tee.splice(
        tap({ pipe: labeled(pipe(), [0.1, 0.26, 0.9]) }),
        VALVE,
        false,
      );
      expect(positionsOf(actions?.[2])).toEqual([0.5]);
      const rest = positionsOf(actions?.[3]);
      expect(rest).toHaveLength(2);
      expect(rest[0]).toEqual(0);
      expect(rest[1]).toBeCloseTo(120 / 140);
    });

    it("should refuse a symbol that runs across the part", () => {
      expect(tee.splice(tap(), turned, false)).toBeNull();
    });

    it("should refuse a symbol that does not fit inside the part", () => {
      expect(tee.splice(tap({ at: at(95, 0) }), VALVE, true)).toBeNull();
    });
  });

  describe("convert", () => {
    const symbol = (name: string): schematic.NodeConfig =>
      Node.createConfig({ variant: "symbol", spec: { type: "builtin", name } });

    /** valve is 40 wide, with port 1 on its left and port 2 on its right, 20 down. */
    const valve = (
      key: string,
      x: number,
      y: number,
      parent?: string,
    ): schematic.Node => ({
      key,
      position: at(x, y),
      zIndex: 0,
      locked: false,
      name: "",
      config: symbol("valve"),
      ...(parent != null && { parent }),
    });

    const junction = (key: string, center: xy.XY): schematic.Node => ({
      key,
      position: xy.translate(center, at(-16, -16)),
      zIndex: 0,
      locked: false,
      name: "",
      config: symbol("cross_junction"),
    });

    const portsOf = (node: schematic.Node): Diagram.Port[] => {
      const { x, y } = node.position;
      if (Node.routingOf(node.config) === "center")
        return [
          { param: "1", position: at(x, y + 16), orientation: "left" },
          { param: "2", position: at(x + 32, y + 16), orientation: "right" },
          { param: "3", position: at(x + 16, y + 32), orientation: "bottom" },
          { param: "4", position: at(x + 16, y), orientation: "top" },
        ];
      return [
        { param: "1", position: at(x, y + 20), orientation: "left" },
        { param: "2", position: at(x + 40, y + 20), orientation: "right" },
      ];
    };

    const line = (
      key: string,
      [sourceNode, sourceParam]: [string, string],
      [targetNode, targetParam]: [string, string],
      config: Partial<schematic.EdgeConfig> = {},
    ): schematic.Edge => ({
      key,
      source: { node: sourceNode, param: sourceParam },
      target: { node: targetNode, param: targetParam },
      zIndex: 0,
      name: "",
      config: { ...Edge.REGISTRY.pipe.defaultConfig(), ...config },
    });

    interface World {
      nodes: schematic.Node[];
      edges: schematic.Edge[];
      /** paths are drawn paths. A pipe without one draws straight between its ports. */
      paths?: Record<string, xy.XY[]>;
      /** extra are more handles of a node, by node key. */
      extra?: Record<string, Diagram.Port[]>;
    }

    const convert = ({
      nodes,
      edges,
      paths = {},
      extra = {},
    }: World): schematic.Action[] => {
      const nodeOf = new Map(nodes.map((n) => [n.key, n]));
      const ports = (key: string): Diagram.Port[] => {
        const node = nodeOf.get(key);
        return node == null ? [] : [...portsOf(node), ...(extra[key] ?? [])];
      };
      const portAt = (h: schematic.Handle): xy.XY | undefined =>
        ports(h.node).find((p) => p.param === h.param)?.position;
      return tee.convert({
        nodes,
        edges,
        portsOf: ports,
        pathOf: (key) => {
          if (paths[key] != null) return paths[key];
          const e = edges.find((edge) => edge.key === key);
          const [from, to] = [e && portAt(e.source), e && portAt(e.target)];
          return from == null || to == null ? undefined : [from, to];
        },
      });
    };

    const apply = ({ nodes, edges }: World, actions: schematic.Action[]): World => {
      const doc = schematic.schematicZ.parse({ name: "converted", nodes, edges });
      const { next } = schematic.reduceAll(doc, actions);
      return { nodes: next.nodes, edges: next.edges };
    };

    /** ends names the ends of each pipe, with the junctions convert adds as j0, j1. */
    const ends = (before: World, after: World): string[] => {
      const known = new Set(before.nodes.map((n) => n.key));
      const added = after.nodes.filter((n) => !known.has(n.key)).map((n) => n.key);
      const name = ({ node, param }: schematic.Handle): string => {
        const i = added.indexOf(node);
        return `${i === -1 ? node : `j${i}`}:${param}`;
      };
      return after.edges.map((e) => `${name(e.source)}>${name(e.target)}`).sort();
    };

    /** shared returns the handles that more than one pipe holds. */
    const shared = (edges: schematic.Edge[]): string[] => {
      const count = new Map<string, number>();
      for (const e of edges)
        for (const h of [e.source, e.target])
          count.set(
            `${h.node}:${h.param}`,
            (count.get(`${h.node}:${h.param}`) ?? 0) + 1,
          );
      return [...count].filter(([, n]) => n > 1).map(([h]) => h);
    };

    // a's port 2 sits at (40, 20). p1 runs right to b, and p2 runs up, then right to c.
    const A = valve("a", 0, 0);
    const B = valve("b", 300, 0);
    const C = valve("c", 300, -200);
    const UP = [at(40, 20), at(60, 20), at(60, -180), at(300, -180)];
    const TWO: World = {
      nodes: [A, B, C],
      edges: [line("p1", ["a", "2"], ["b", "1"]), line("p2", ["a", "2"], ["c", "1"])],
      paths: { p2: UP },
    };

    it("should tee the first pipe AWAY out and join the other to the side it heads", () => {
      const actions = convert(TWO);
      const after = apply(TWO, actions);
      expect(ends(TWO, after)).toEqual(["a:2>j0:1", "j0:2>b:1", "j0:4>c:1"]);
      const j = after.nodes.find(
        (n) =>
          n.key ===
          (actions[0] as { setNode: { node: schematic.Node } }).setNode.node.key,
      );
      expect(j?.position).toEqual(at(40 + AWAY - 16, 4));
    });

    it("should return no actions when no handle holds two pipes", () => {
      const world = { nodes: [A, B], edges: [line("p1", ["a", "2"], ["b", "1"])] };
      expect(convert(world)).toEqual([]);
    });

    describe("where two handles of a symbol meet", () => {
      // a's handle 3 sits at the point of its handle 2.
      const TWIN: Diagram.Port = {
        param: "3",
        position: at(40, 20),
        orientation: "right",
      };

      it("should tee two pipes that end on the two handles", () => {
        const world: World = {
          ...TWO,
          edges: [
            line("p1", ["a", "2"], ["b", "1"]),
            line("p2", ["a", "3"], ["c", "1"]),
          ],
          extra: { a: [TWIN] },
        };
        const after = apply(world, convert(world));
        expect(ends(world, after)).toEqual(["a:2>j0:1", "j0:2>b:1", "j0:4>c:1"]);
        expect(convert({ ...after, extra: world.extra })).toEqual([]);
      });

      it("should chain from the handle of the pipe that keeps the point", () => {
        // p2 is seen first, on handle 2, but p1 keeps the point from handle 3.
        const bend = (y: number): xy.XY[] => [
          at(40, 20),
          at(60, 20),
          at(60, y + 20),
          at(300, y + 20),
        ];
        const world: World = {
          nodes: [
            A,
            valve("b", 600, 0),
            valve("c", 300, -200),
            valve("d", 300, 200),
            valve("e", 300, -300),
            valve("f", 300, 300),
          ],
          edges: [
            line("p2", ["a", "2"], ["c", "1"]),
            line("p1", ["a", "3"], ["b", "1"]),
            line("p3", ["a", "3"], ["d", "1"]),
            line("p4", ["a", "2"], ["e", "1"]),
            line("p5", ["a", "3"], ["f", "1"]),
          ],
          paths: { p2: bend(-200), p3: bend(200), p4: bend(-300), p5: bend(300) },
          extra: { a: [TWIN] },
        };
        const actions = convert(world);
        expect(ends(world, apply(world, actions))).toEqual([
          "a:3>j0:1",
          "j0:2>j1:1",
          "j0:3>d:1",
          "j0:4>c:1",
          "j1:2>b:1",
          "j1:3>f:1",
          "j1:4>e:1",
        ]);
        const centers = actions.flatMap((a) =>
          a.type === "set_node"
            ? [xy.translate(a.setNode.node.position, at(16, 16))]
            : [],
        );
        expect(centers).toEqual([at(40 + AWAY, 20), at(40 + 2 * AWAY, 20)]);
      });
    });

    it("should do nothing in a second pass", () => {
      const after = apply(TWO, convert(TWO));
      expect(shared(after.edges)).toEqual([]);
      expect(convert(after)).toEqual([]);
    });

    it("should add the same keys in a second conversion of the same schematic", () => {
      const first = convert(TWO);
      expect(convert(TWO)).toEqual(first);
      expect(apply(apply(TWO, first), first)).toEqual(apply(TWO, first));
    });

    it("should keep every pipe at a converted handle that holds a new pipe", () => {
      const first = apply(TWO, convert(TWO));
      const D = valve("d", 300, 200);
      const later: World = {
        nodes: [...first.nodes, D],
        edges: [...first.edges, line("q", ["a", "2"], ["d", "1"])],
        paths: { q: [at(40, 20), at(60, 20), at(60, 220), at(300, 220)] },
      };
      const after = apply(later, convert(later));
      expect(shared(after.edges)).toEqual([]);
      expect(after.nodes).toEqual(expect.arrayContaining(first.nodes));
      expect(ends({ ...TWO, nodes: [...TWO.nodes, D] }, after)).toEqual([
        "a:2>j1:4",
        "j0:2>b:1",
        "j0:4>c:1",
        "j1:1>j0:1",
        "j1:3>d:1",
      ]);
    });

    it("should run the stub out of the handle as a tube, before a signal line", () => {
      const world: World = {
        ...TWO,
        edges: [
          line("p1", ["a", "2"], ["c", "1"], { variant: "electric" }),
          line("p2", ["a", "2"], ["b", "1"]),
        ],
        paths: { p1: UP },
      };
      const after = apply(world, convert(world));
      expect(ends(world, after)).toEqual(["a:2>j0:1", "j0:2>b:1", "j0:4>c:1"]);
      const stub = after.edges.find((e) => e.source.node === "a");
      expect(stub?.config.variant).toBe("pipe");
      const signal = after.edges.find((e) => e.target.node === "c");
      expect(signal?.config.variant).toBe("electric");
    });

    it("should chain a junction AWAY further for each two more pipes", () => {
      const far = (key: string, y: number): schematic.Node => valve(key, 300, y);
      const nodes = [
        A,
        valve("b", 600, 0),
        far("c", -200),
        far("d", 200),
        far("e", -300),
        far("f", 300),
      ];
      const bend = (y: number): xy.XY[] => [
        at(40, 20),
        at(60, 20),
        at(60, y + 20),
        at(300, y + 20),
      ];
      const world: World = {
        nodes,
        edges: [
          line("p1", ["a", "2"], ["b", "1"]),
          line("p2", ["a", "2"], ["c", "1"]),
          line("p3", ["a", "2"], ["d", "1"]),
          line("p4", ["a", "2"], ["e", "1"]),
          line("p5", ["a", "2"], ["f", "1"]),
        ],
        paths: { p2: bend(-200), p3: bend(200), p4: bend(-300), p5: bend(300) },
      };
      const actions = convert(world);
      const after = apply(world, actions);
      expect(ends(world, after)).toEqual([
        "a:2>j0:1",
        "j0:2>j1:1",
        "j0:3>d:1",
        "j0:4>c:1",
        "j1:2>b:1",
        "j1:3>f:1",
        "j1:4>e:1",
      ]);
      const centers = actions.flatMap((a) =>
        a.type === "set_node"
          ? [xy.translate(a.setNode.node.position, at(16, 16))]
          : [],
      );
      expect(centers).toEqual([at(40 + AWAY, 20), at(40 + 2 * AWAY, 20)]);
    });

    describe("a handle of a junction", () => {
      // j centers on (200, 20), so its port 1 sits at (184, 20).
      const J = junction("j", at(200, 20));
      const D = valve("d", 0, -200);
      // q2 runs from d down to the center of j, then left out of port 1.
      const DOWN = [at(40, -180), at(150, -180), at(150, 20), at(200, 20)];

      it("should move the extra pipes to the free ports on the side each heads", () => {
        const world: World = {
          nodes: [A, D, J],
          edges: [
            line("q1", ["a", "2"], ["j", "1"]),
            line("q2", ["d", "2"], ["j", "1"]),
          ],
          paths: { q2: DOWN },
        };
        const after = apply(world, convert(world));
        expect(after.nodes).toHaveLength(3);
        expect(ends(world, after)).toEqual(["a:2>j:1", "d:2>j:4"]);
      });

      it("should add a second junction only when every port is in use", () => {
        const world: World = {
          nodes: [
            A,
            D,
            J,
            valve("r", 400, 0),
            valve("s", 400, 200),
            valve("t", 400, -200),
          ],
          edges: [
            line("q1", ["a", "2"], ["j", "1"]),
            line("q2", ["d", "2"], ["j", "1"]),
            line("r", ["j", "2"], ["r", "1"]),
            line("s", ["j", "3"], ["s", "1"]),
            line("t", ["j", "4"], ["t", "1"]),
          ],
          paths: { q1: [at(40, 20), at(200, 20)], q2: DOWN },
        };
        const after = apply(world, convert(world));
        expect(ends(world, after)).toEqual([
          "a:2>j0:1",
          "d:2>j0:4",
          "j0:2>j:1",
          "j:2>r:1",
          "j:3>s:1",
          "j:4>t:1",
        ]);
      });
    });

    it("should drop the corners of a moved pipe that lie behind its tee", () => {
      const world: World = {
        ...TWO,
        edges: [
          line("p1", ["a", "2"], ["b", "1"]),
          line("p2", ["a", "2"], ["c", "1"], { bends: [at(60, 20), at(60, -180)] }),
        ],
      };
      const moved = apply(world, convert(world)).edges.find(
        (e) => e.target.node === "c",
      );
      expect(moved?.config.bends).toEqual([at(60, -180)]);
    });

    it("should turn the dragged path of a moved pipe into corners", () => {
      const world: World = {
        ...TWO,
        edges: [
          line("p1", ["a", "2"], ["b", "1"]),
          line("p2", ["a", "2"], ["c", "1"], {
            segments: [{ direction: "x", length: 20 }],
          }),
        ],
      };
      const moved = apply(world, convert(world)).edges.find(
        (e) => e.target.node === "c",
      );
      expect(moved?.config.segments).toEqual([]);
      expect(moved?.config.bends).toEqual([at(60, -180)]);
    });

    it("should keep where the label copies of a moved pipe sit along it", () => {
      const world: World = {
        ...TWO,
        edges: [TWO.edges[0], labeled(TWO.edges[1], [0.3])],
      };
      const moved = apply(world, convert(world)).edges.find(
        (e) => e.target.node === "c",
      );
      expect(moved?.config.label.positions).toEqual([{ along: 0.3, below: false }]);
    });

    it("should put the junction in the group of the symbol that holds the handle", () => {
      const world: World = { ...TWO, nodes: [valve("a", 0, 0, "g"), B, C] };
      const [first] = convert(world);
      expect(first).toMatchObject({ setNode: { node: { parent: "g" } } });
    });

    it("should leave a pipe that loops back to its own symbol", () => {
      const loop = line("l", ["a", "2"], ["a", "1"]);
      const alone: World = { ...TWO, edges: [TWO.edges[0], loop] };
      expect(convert(alone)).toEqual([]);
      const world: World = { ...TWO, edges: [...TWO.edges, loop] };
      const after = apply(world, convert(world));
      expect(after.edges.find((e) => e.key === "l")).toEqual(loop);
    });

    it("should keep both of two pipes with the same ends", () => {
      const world: World = {
        nodes: [A, B],
        edges: [line("p1", ["a", "2"], ["b", "1"]), line("p2", ["a", "2"], ["b", "1"])],
      };
      const after = apply(world, convert(world));
      expect(shared(after.edges)).toEqual([]);
      const joined = ends(world, after);
      expect(joined).toHaveLength(4);
      expect(joined).toEqual(expect.arrayContaining(["a:2>j0:1", "j1:2>b:1"]));
      expect(joined.filter((e) => /^j0:\d>j1:\d$/.test(e))).toHaveLength(2);
    });
  });
});
