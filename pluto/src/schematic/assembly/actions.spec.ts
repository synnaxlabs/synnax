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
import { assert, describe, expect, it } from "vitest";

import { Assembly } from "@/schematic/assembly";
import { Group } from "@/schematic/group";
import { Layers } from "@/schematic/layers";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";

const initial = () =>
  schematic.schematicZ.parse({
    name: "mixing",
    nodes: [
      { key: "outer", position: xy.ZERO, config: { variant: "group_box" } },
      {
        key: "other",
        parent: "outer",
        position: { x: 500, y: 100 },
        config: { variant: "tank" },
      },
      {
        key: "t",
        parent: "outer",
        position: { x: 100, y: 100 },
        config: {
          variant: "tank",
          dimensions: { width: 125, height: 200 },
          heads: "dished",
          channel: 17,
        },
      },
    ],
  });

const edit = (s: schematic.Schematic, actions: schematic.Action[]) =>
  schematic.reduceAll(
    s,
    Group.refitBoxes(
      s,
      Assembly.reflow(s, Group.fanOutMoves(s, Order.stackNew(s, actions))),
    ),
  ).next;
const add = (s: schematic.Schematic, kind: Assembly.Accessory) => {
  const host = s.nodes.find((n) => n.key === "t");
  assert(host != null && Assembly.isHost(host));
  return edit(s, Assembly.attach(host, kind, s.nodes, s.edges));
};

describe("Tank assembly", () => {
  it("should start a mounted agitator with a whole shaft length", () => {
    const state = initial();
    const host = state.nodes.find((n) => n.key === "t");
    assert(host != null && Assembly.isHost(host));
    host.config.dimensions.height = 201;
    const mounted = add(state, "agitator");
    expect(
      mounted.nodes.find((n) => Assembly.kindOf(n) === "agitator")?.config,
    ).toMatchObject({
      shaftLength: 151,
    });
  });

  it("should keep the original tank and the new parts in their own group, with no duplicate parts", () => {
    const s = add(add(add(initial(), "coil"), "jacket"), "agitator");
    const host = s.nodes.find((n) => n.key === "t");
    assert(host != null && Assembly.isHost(host));
    const group = s.nodes.find((n) => n.key === host.parent);
    expect(group).toMatchObject({
      parent: "outer",
      config: { variant: "group_box", assembly: true },
    });
    expect(s.nodes.find((n) => n.key === "other")?.parent).toBe("outer");
    expect(s.nodes.filter((n) => n.parent === host.parent)).toHaveLength(4);
    expect(Assembly.accessoriesOf(host, s.nodes, s.edges)).toMatchObject({
      hasJacket: true,
      hasCoil: true,
      hasAgitator: true,
    });
    expect(Assembly.attach(host, "jacket", s.nodes, s.edges)).toHaveLength(0);
    const moved = edit(s, [
      schematic.setNodePosition({
        key: group!.key,
        position: xy.translate(group!.position, { x: 15, y: 10 }),
      }),
    ]);
    for (const node of s.nodes.filter((n) => n.parent === host.parent))
      expect(moved.nodes.find((n) => n.key === node.key)?.position).toEqual(
        xy.translate(node.position, { x: 15, y: 10 }),
      );
  });
  it("should keep level channels, turns and a mounted agitator when changing tank dimensions or coverage", () => {
    const s = add(add(add(initial(), "coil"), "jacket"), "agitator");
    const jacket = s.nodes.find((n) => Assembly.kindOf(n) === "jacket")!;
    const coil = s.nodes.find((n) => Assembly.kindOf(n) === "coil")!;
    const mixer = s.nodes.find((n) => Assembly.kindOf(n) === "agitator")!;
    const configured = edit(s, [
      schematic.set({ path: ["nodes", jacket.key, "config", "channel"], value: 83 }),
      schematic.set({ path: ["nodes", coil.key, "config", "turns"], value: 6 }),
      schematic.set({
        path: ["nodes", jacket.key, "config", "jacketCoverage"],
        value: 45,
      }),
    ]);
    const changed = edit(configured, [
      schematic.set({
        path: ["nodes", "t", "config", "dimensions", "width"],
        value: 150,
      }),
      schematic.set({
        path: ["nodes", "t", "config", "dimensions", "height"],
        value: 300,
      }),
    ]);
    expect(changed.nodes.find((n) => n.key === jacket.key)).toMatchObject({
      position: { x: 84, y: 265 },
      config: {
        dimensions: { width: 182, height: 151 },
        channel: 83,
        jacketCoverage: 45,
        heads: "dished",
      },
    });
    expect(changed.nodes.find((n) => n.key === coil.key)).toMatchObject({
      position: { x: 100, y: 173.2 },
      config: { turns: 6, scale: 1.2 },
    });
    expect(changed.nodes.find((n) => n.key === mixer.key)?.position.x).toBeCloseTo(
      mixer.position.x + 12.5,
    );
    expect(changed.nodes.find((n) => n.key === "t")?.config).toMatchObject({
      channel: 17,
    });
    expect(changed.edges).toEqual(s.edges);
  });
  it.each(["t", "jacket", "group"])(
    "should dissolve the assembly on removal of %s, keeping the other members",
    (item) => {
      const s = add(initial(), "jacket");
      const jacket = s.nodes.find((n) => Assembly.kindOf(n) === "jacket")!;
      const key =
        item === "group" ? jacket.parent! : item === "jacket" ? jacket.key : "t";
      const next = edit(s, [schematic.removeNode({ key })]);
      expect(
        next.nodes.filter((n) => n.key !== "outer").every((n) => n.parent === "outer"),
      ).toBe(true);
      expect(next.nodes).toHaveLength(item === "group" ? 4 : 3);
    },
  );
  it("should keep the parts and coverage editable when ungrouped", () => {
    const s = add(add(initial(), "jacket"), "agitator");
    const jacket = s.nodes.find((n) => Assembly.kindOf(n) === "jacket")!;
    const result = Group.ungroupActions([jacket.parent!], s.nodes);
    assert(result != null);
    const freed = edit(s, result.actions);
    expect(freed.nodes).toHaveLength(s.nodes.length - 1);
    expect(freed.edges).toEqual(s.edges);
    const adjusted = edit(freed, [
      schematic.set({
        path: ["nodes", jacket.key, "config", "jacketCoverage"],
        value: 50,
      }),
    ]);
    expect(adjusted.nodes.find((n) => n.key === jacket.key)).toMatchObject({
      parent: "outer",
      position: { x: 84, y: 200 },
      config: { dimensions: { height: 116, width: 157 } },
    });
    expect(adjusted.nodes.find((n) => n.key === "t")).toEqual(
      freed.nodes.find((n) => n.key === "t"),
    );
  });

  it("should keep a sphere square when a coil limits its diameter", () => {
    const sphere = edit(add(initial(), "coil"), [
      schematic.set({ path: ["nodes", "t", "config", "shape"], value: "sphere" }),
      schematic.set({
        path: ["nodes", "t", "config", "dimensions"],
        value: { width: 35, height: 35 },
      }),
    ]);
    expect(sphere.nodes.find((n) => n.key === "t")?.config).toMatchObject({
      shape: "sphere",
      dimensions: { width: 44, height: 44 },
    });
  });

  it("should leave a small tank unchanged on add and keep the coil drawable on a later resize", () => {
    const tiny = [
      schematic.set({
        path: ["nodes", "t", "config", "dimensions", "width"],
        value: 12,
      }),
      schematic.set({
        path: ["nodes", "t", "config", "dimensions", "height"],
        value: 16,
      }),
    ];
    const small = edit(initial(), tiny);
    expect(add(small, "coil")).toEqual(small);
    const shrunk = edit(add(initial(), "coil"), tiny);
    expect(shrunk.nodes.find((n) => n.key === "t")?.config).toMatchObject({
      dimensions: { width: 35, height: 44 },
    });
    expect(
      shrunk.nodes.find((n) => Assembly.kindOf(n) === "coil")?.config,
    ).toMatchObject({
      scale: 0.275,
    });
  });

  it("should reject layer drops into a tank assembly and keep it out of container conversion", () => {
    const { nodes } = add(initial(), "jacket");
    const group = nodes.find((n) => n.key === "t")!.parent!;
    for (const [target, zone] of [
      [group, "inside"],
      ["t", "before"],
      ["t", "after"],
    ] as const)
      expect(Layers.move({ nodes, moving: ["other"], target, zone })).toEqual([]);
    expect(
      Group.convertActions({
        nodes,
        key: group,
        size: { width: 300, height: 300 },
        centerOf: () => xy.ZERO,
      }),
    ).toBeNull();
  });

  it.each(["tank", "last part"])(
    "should dissolve an assembly when the %s moves out in Layers",
    (item) => {
      const s = add(initial(), "jacket");
      const jacket = s.nodes.find((n) => Assembly.kindOf(n) === "jacket")!;
      const moving = item === "tank" ? "t" : jacket.key;
      const next = edit(
        s,
        Layers.move({
          nodes: s.nodes,
          moving: [moving],
          target: "outer",
          zone: "before",
        }),
      );
      expect(next.nodes.find((n) => n.key === moving)?.parent).toBeUndefined();
      expect(
        next.nodes.find((n) => n.key === (item === "tank" ? jacket.key : "t"))?.parent,
      ).toBe("outer");
      expect(next.nodes.some((n) => n.key === jacket.parent)).toBe(false);
    },
  );

  it("should keep an assembly after one of several accessories moves to a different group", () => {
    const s = add(add(initial(), "jacket"), "coil");
    const jacket = s.nodes.find((n) => Assembly.kindOf(n) === "jacket")!;
    const next = edit(
      s,
      Layers.move({
        nodes: s.nodes,
        moving: [jacket.key],
        target: "other",
        zone: "after",
      }),
    );
    expect(next.nodes.find((n) => n.key === jacket.key)?.parent).toBe("outer");
    expect(next.nodes.filter((n) => n.parent === jacket.parent)).toHaveLength(2);
  });

  it("should follow the off-center nozzle as the head changes under a mounted drive", () => {
    const busy = edit(initial(), [
      schematic.addEdge({
        edge: {
          key: "supply",
          source: { node: "other", param: "4" },
          target: { node: "t", param: "1" },
          config: { variant: "pipe" },
        },
      }),
    ]);
    const mounted = add(busy, "agitator");
    const drive = mounted.nodes.find((n) => Assembly.kindOf(n) === "agitator")!;
    const neck = mounted.edges.find((e) => e.source.node === drive.key)!;
    expect(neck.target.param).not.toBe("1");
    const at = (s: schematic.Schematic) => {
      const { config } = s.nodes.find((n) => n.key === "t")!;
      assert(config.variant === "tank");
      const nozzle = Node.Tank.placed(config.nozzles)[neck.target.param];
      return Node.Tank.pointOf(config.dimensions, Node.Tank.outlineOf(config), nozzle);
    };
    const rounded = edit(mounted, [
      schematic.set({ path: ["nodes", "t", "config", "heads"], value: "round" }),
    ]);
    const offset = xy.sub(at(rounded), at(mounted));
    expect(offset.y).not.toBe(0);
    expect(rounded.nodes.find((n) => n.key === drive.key)?.position).toEqual(
      xy.translate(drive.position, offset),
    );
    expect(rounded.edges).toEqual(mounted.edges);
  });

  it("should preserve a stored compound drawing and copies of it", () => {
    const s = initial();
    const config = schematic.nodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "heat_exchanger_coil" },
    });
    const prior = edit(s, [
      schematic.setNode({ node: { key: "old", config, position: xy.ZERO } }),
    ]);
    const next = edit(
      prior,
      Assembly.placement({
        key: "new",
        name: "HX-1",
        config,
        position: { x: 60, y: 80 },
      }),
    );
    expect(next.nodes.find((n) => n.key === "old")?.config).toEqual(config);
    expect(next.nodes.find((n) => n.key === "new")).toMatchObject({
      name: "Tank assembly",
      config: { variant: "group_box", assembly: true },
    });
    const tank = next.nodes.find(
      (n) => n.parent === "new" && n.config.variant === "tank",
    );
    expect(tank?.name).toBe("HX-1");
  });
});
