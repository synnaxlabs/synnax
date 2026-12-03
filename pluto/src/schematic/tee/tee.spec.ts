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

const at = (x: number, y: number): xy.XY => ({ x, y });

const pipe = (bends: xy.XY[] = []): schematic.Edge => ({
  key: "p",
  source: { node: "a", param: "2" },
  target: { node: "b", param: "1" },
  zIndex: 0,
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
      level: "small",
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

    it("should keep each label copy on its side", () => {
      const [, , head, rest] = tee.tee(
        tap({ pipe: labeled(pipe(), [0.1, 0.75], "N2", true) }),
        "bottom",
      ).actions;
      expect(sidesOf(head)).toEqual([true]);
      expect(sidesOf(rest)).toEqual([true]);
    });
  });

  describe("heal", () => {
    const node = (key: string, variant: Node.Variant = "tank"): schematic.Node => ({
      key,
      position: at(0, 0),
      zIndex: 0,
      locked: false,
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
      config: { ...Edge.REGISTRY.pipe.defaultConfig(), bends },
    });
    const J: schematic.Node = {
      key: "j",
      position: at(84, -16),
      zIndex: 0,
      locked: false,
      config: Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "cross_junction" },
      }),
    };
    const current = (edges: schematic.Edge[]): schematic.Schematic => ({
      key: "s",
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
});
