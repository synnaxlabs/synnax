// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient, requestsTo, spyOnSend } from "@synnaxlabs/client/testutil";
import type { Middleware } from "@synnaxlabs/freighter";
import { type location, sleep, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { page } from "vitest/browser";

import { Schematic } from "@/schematic";
import {
  center,
  client,
  ends,
  frame,
  midpoint,
  near,
  type NewEdge,
  type NewNode,
  pipe,
  pointsOf,
  port,
  query,
  type Rendered,
  renderSchematic,
  rightClick,
  valve,
} from "@/schematic/editing/testutil";

const CORNER = Schematic.Edge.Segmented.CORNER_ATTRIBUTE;

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("line menu", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })];

    // The ports of a and b sit at (169.5, 118) and (402.6, 318).
    const BENT = pipe("e", ["a", "2"], ["b", "1"], {
      bends: [
        { x: 300, y: 118 },
        { x: 300, y: 318 },
      ],
    });

    const pick = async (name: RegExp): Promise<void> => {
      const item = await screen.findByRole("menuitem", { name, hidden: true });
      await act(async () => {
        fireEvent.click(item);
        await frame();
      });
    };

    it("should make a corner 45° and square again", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      const corner = await waitFor(() => query(`[${CORNER}="1"]`));
      await rightClick(center(corner));
      await pick(/Make corner 45°/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(3),
      );
      await rightClick(center(await waitFor(() => query(`[${CORNER}="1"]`))));
      await pick(/Make corner square/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toHaveLength(2),
      );
    });

    it("should make every corner of the selected lines 45°", async () => {
      const s = await renderSchematic(
        [...NODES, valve("c", { x: 500, y: 100 }), valve("d", { x: 800, y: 300 })],
        [
          BENT,
          pipe("f", ["c", "2"], ["d", "1"], {
            bends: [
              { x: 700, y: 118 },
              { x: 700, y: 318 },
            ],
          }),
        ],
        ["e", "f"],
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners 45°/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([4, 4]),
      );
      await rightClick(midpoint("e"));
      await pick(/Make corners square/);
      await waitFor(async () =>
        expect(
          (await s.stored()).edges.map((e) => e.config.bends.length).sort(),
        ).toEqual([2, 2]),
      );
    });

    it("should select the symbols and lines joined to a line", async () => {
      await renderSchematic(
        [...NODES, valve("x", { x: 700, y: 100 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
      );
      await rightClick(midpoint("e"));
      await pick(/Select connected/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("a") && selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    it("should select each symbol of the same kind from a symbol's menu", async () => {
      await renderSchematic(
        [
          ...NODES,
          {
            key: "x",
            position: { x: 700, y: 100 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "ball_valve" },
              orientation: "left",
            },
          },
        ],
        [],
        ["a"],
      );
      await rightClick(center(query('.react-flow__node[data-id="a"]')));
      await pick(/Select same kind/);
      const selected = (key: string): boolean =>
        query(`.react-flow__node[data-id="${key}"]`).classList.contains("selected");
      await waitFor(() => expect(selected("b")).toBe(true));
      expect(selected("x")).toBe(false);
    });

    const pressMenuKey = async (): Promise<void> => {
      const canvas = query(".pluto-diagram__container");
      if (!(canvas instanceof HTMLElement)) throw new Error("no canvas to focus");
      canvas.focus();
      await act(async () => {
        fireEvent.keyDown(canvas, { key: "Shift", code: "ShiftLeft", shiftKey: true });
        fireEvent.keyDown(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "F10", code: "F10", shiftKey: true });
        fireEvent.keyUp(canvas, { key: "Shift", code: "ShiftLeft" });
        await frame();
      });
    };

    it("should open the menu over the selection on Shift+F10", async () => {
      // A symbol far below puts a at the top of the view, so the menu fits under it.
      await renderSchematic([...NODES, valve("c", { x: 400, y: 700 })], [], ["a"]);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const symbol = query('.react-flow__node[data-id="a"]').getBoundingClientRect();
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(symbol.left);
      expect(left).toBeLessThan(symbol.right);
      expect(top).toBeGreaterThan(symbol.top);
      expect(top).toBeLessThan(symbol.bottom);
    });

    it("should open the menu over a selected straight line on Shift+F10", async () => {
      await renderSchematic(
        [...NODES, valve("c", { x: 400, y: 100 })],
        [pipe("h", ["a", "2"], ["c", "1"])],
        ["h"],
      );
      const [from, to] = pointsOf("h");
      expect(to.y).toBeCloseTo(from.y);
      await pressMenuKey();
      const menu = await screen.findByRole("menu", { hidden: true });
      const { left, top } = menu.getBoundingClientRect();
      expect(left).toBeGreaterThan(from.x);
      expect(left).toBeLessThan(to.x);
      expect(top).toBeCloseTo(from.y, 0);
    });

    it("should route a drawn pipe automatically", async () => {
      const s = await renderSchematic(NODES, [BENT], ["e"]);
      await rightClick(midpoint("e"));
      await pick(/Route automatically/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.bends).toEqual([]),
      );
    });

    it("should draw the name of a line and rename it in place", async () => {
      const s = await renderSchematic(NODES, [
        { ...pipe("e", ["a", "2"], ["b", "1"]), name: "LOX feed" },
      ]);
      const label = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="0"]`),
      );
      fireEvent.doubleClick(label);
      const field = await waitFor(() => query("[contenteditable='true']"));
      if (!(field instanceof HTMLElement)) throw new Error("no label field");
      expect(field.textContent).toBe("LOX feed");
      field.innerText = "LOX main";
      fireEvent.keyDown(field, { key: "Enter" });
      await waitFor(async () => {
        const [edge] = (await s.stored()).edges;
        expect(edge).toMatchObject({
          name: "LOX main",
          config: { label: { text: "" } },
        });
      });
    });

    it("should add a copy of a label where the menu opens, and remove it", async () => {
      const s = await renderSchematic(NODES, [
        pipe("e", ["a", "2"], ["b", "1"], {
          label: { text: "Feed", hidden: false, level: "small", positions: [] },
        }),
      ]);
      await rightClick(midpoint("e"));
      await pick(/Add label here/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(2),
      );
      const copy = await waitFor(() =>
        query(`[${Schematic.Edge.Segmented.LABEL_ATTRIBUTE}="1"]`),
      );
      await rightClick(center(copy));
      await pick(/Remove label/);
      await waitFor(async () =>
        expect((await s.stored()).edges[0].config.label.positions).toHaveLength(1),
      );
    });
  });

  describe("conversion", () => {
    // A copy of the parts of a schematic that v0.62 stored where lines share a
    // connection point: two valves, and two junctions with all four ports in use.
    const part = (
      key: string,
      x: number,
      y: number,
      name: string,
      orientation: location.Outer,
    ): NewNode => ({
      key,
      position: { x, y },
      config: { variant: "symbol", spec: { type: "builtin", name }, orientation },
    });
    const NODES = [
      part("n36", 900, 560, "solenoid_valve", "top"),
      part("n67", 1205, 370, "solenoid_valve", "top"),
      part("n68", 1065, 790, "cross_junction", "left"),
      part("n69", 1125, 775, "solenoid_valve", "left"),
      part("n70", 1280, 765, "vacuum_pump", "left"),
      part("n71", 1210, 715, "relief_valve", "left"),
      part("n89", 1665, 230, "compressor", "left"),
      part("n90", 1565, 290, "solenoid_valve", "left"),
      part("n91", 1830, 235, "relief_valve", "top"),
      part("n92", 1475, 370, "cross_junction", "left"),
      part("n94", 1475, 425, "cross_junction", "left"),
      part("n95", 1460, 470, "solenoid_valve", "top"),
      part("n96", 1585, 455, "solenoid_valve", "top"),
      part("n102", 1460, 810, "solenoid_valve", "top"),
      part("n126", 1775, 830, "manual_valve", "top"),
      part("n128", 1475, 935, "cross_junction", "left"),
      part("n130", 1350, 860, "solenoid_valve", "left"),
      part("n131", 1325, 925, "solenoid_valve", "left"),
      part("n132", 1590, 850, "relief_valve", "top"),
    ].map((n) => ({
      ...n,
      position: { x: n.position.x - 850, y: n.position.y - 200 },
    }));
    const line = (
      key: string,
      source: string,
      target: string,
      strokeWidth: number,
    ): NewEdge => {
      const [sn, sp] = source.split(":");
      const [tn, tp] = target.split(":");
      return pipe(key, [sn, sp], [tn, tp], { strokeWidth });
    };
    const EDGES = [
      line("e81", "n68:2", "n69:1", 2),
      line("e82", "n69:2", "n70:1", 2),
      line("e83", "n69:1", "n71:1", 1),
      line("e107", "n89:4", "n90:2", 2),
      line("e109", "n91:1", "n90:2", 1),
      line("e112", "n90:1", "n92:2", 2),
      line("e114", "n92:3", "n94:4", 3),
      line("e115", "n67:1", "n94:1", 2),
      line("e116", "n94:3", "n95:2", 2),
      line("e117", "n94:2", "n96:2", 2),
      line("e124", "n36:2", "n94:1", 2),
      line("e133", "n102:1", "n128:4", 3),
      line("e134", "n128:2", "n126:1", 3),
      line("e136", "n128:1", "n131:2", 2),
      line("e144", "n130:2", "n128:3", 2),
      line("e145", "n132:2", "n128:2", 1),
    ];

    /** sharedOf returns each handle that more than one line holds. */
    const sharedOf = ({ edges }: schematic.Schematic): string[] => {
      const handles = edges
        .flatMap((e) => [e.source, e.target])
        .map(({ node, param }) => `${node}:${param}`);
      return [...new Set(handles.filter((h, i) => handles.indexOf(h) !== i))].sort();
    };

    const SHARED = ["n128:2", "n69:1", "n90:2", "n94:1"];

    /** convert renders the schematic for a viewer, then turns on edit mode and waits
     * for the tees. */
    const convert = async (): Promise<Rendered> => {
      const s = await renderSchematic(NODES, EDGES, [], { editable: false });
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(SHARED);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      return s;
    };

    it("should put tees at the shared points of a v0.62 schematic only once a person edits it", async () => {
      const s = await convert();
      const { nodes, edges } = await s.stored();
      const added = nodes.filter((n) => !NODES.some((m) => m.key === n.key));
      expect(added).toHaveLength(4);
      for (const j of added)
        expect(
          edges.filter((e) => e.source.node === j.key || e.target.node === j.key),
        ).toHaveLength(3);
    });

    // The second client stands in for another Console that opened the schematic before
    // it converted, and sends the same conversion.
    it("should hold one set of tees when a second client sends the same conversion", async () => {
      const sent = vi.spyOn(client.schematics, "dispatch");
      onTestFinished(() => sent.mockRestore());
      const s = await renderSchematic(NODES, EDGES, [], { editable: false });
      const remote = createTestClient();
      await remote.schematics.retrieve({ key: s.key });
      const remoteSent = spyOnSend(remote);
      // A new client reads what the Core holds, not a cache.
      const read = async () => {
        const { nodes, edges } = await createTestClient().schematics.retrieve({
          key: s.key,
        });
        return { nodes, edges };
      };
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      const converted = await read();
      const conversion = sent.mock.calls.find(
        ([, , opts]) => opts?.unrecorded === true,
      );
      assert(conversion != null);
      await remote.schematics.dispatch(...conversion);
      expect(requestsTo(remoteSent, "/schematic/dispatch")).toHaveLength(1);
      expect(await read()).toEqual(converted);
      const added = converted.nodes.filter((n) => !NODES.some((m) => m.key === n.key));
      expect(added).toHaveLength(SHARED.length);
    });

    it("should give no line the color of the symbol it leaves", async () => {
      // A new pipe out of a colored tank takes its color. A converted line keeps none.
      const red = { type: "fixed", value: "#ff0000" } as const;
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: xy.ZERO,
            config: { variant: "tank", strokeColor: red },
          },
          valve("v1", { x: 400, y: 0 }),
          valve("v2", { x: 400, y: 200 }),
        ],
        [pipe("q1", ["t", "8"], ["v1", "1"]), pipe("q2", ["t", "8"], ["v2", "1"])],
        [],
        { editable: false },
      );
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
      const { edges } = await s.stored();
      expect(edges).toHaveLength(3);
      expect(edges.filter((e) => e.config.strokeColor != null)).toEqual([]);
    });

    it("should put tees at the shared points once a symbol with no lines measures last", async () => {
      // React Flow measures a symbol only once its box has a size. An important rule in
      // the first layer beats the important border Pluto gives every symbol.
      const hidden = document.createElement("style");
      hidden.textContent = `@layer lyra.base {
        .react-flow__node[data-id="late"] {
          width: 0 !important;
          height: 0 !important;
          border: 0 !important;
        }
      }`;
      document.head.appendChild(hidden);
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("c", { x: 400, y: 200 }),
          valve("late", { x: 700, y: 400 }),
        ],
        [pipe("p1", ["a", "2"], ["b", "1"]), pipe("p2", ["a", "2"], ["c", "1"])],
      );
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(["a:2"]);
      hidden.remove();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should put tees at the shared points when the router finds no path for a line", async () => {
      // Four tanks wall valve d in, so no path reaches it.
      const wall = (
        key: string,
        x: number,
        y: number,
        width: number,
        height: number,
      ) => ({
        key,
        position: { x, y },
        config: { variant: "tank" as const, dimensions: { width, height } },
      });
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("c", { x: 400, y: 200 }),
          wall("top", 400, 380, 300, 40),
          wall("bottom", 400, 580, 300, 40),
          wall("left", 400, 380, 40, 240),
          wall("right", 660, 380, 40, 240),
          valve("d", { x: 500, y: 480 }),
          valve("e", { x: 900, y: 480 }),
        ],
        [pipe("p1", ["a", "2"], ["b", "1"]), pipe("p2", ["a", "2"], ["c", "1"])],
        [],
        { editable: false },
      );
      // The render waits for every line to draw, so the line that cannot comes after.
      await client.schematics.dispatch(s.key, [
        schematic.addEdge({ edge: pipe("q", ["d", "2"], ["e", "1"]) }),
      ]);
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(document.querySelector(`.react-flow__edge[data-id="q"] path`)).toBeNull();
      expect(sharedOf(await s.stored())).toEqual(["a:2"]);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should skip the lines of a custom symbol that has not loaded, and convert them at the next edit", async () => {
      const data = Schematic.Node.BUILTINS.get("valve");
      if (data == null) throw new Error("no built-in valve");
      const symbol = await client.schematics.symbols.create({
        name: `valve_${uuid.create()}`,
        data,
      });
      // The viewer connects after the symbol exists, so it must fetch it. The fetch
      // waits until the spec lets it go.
      let release = (): void => {};
      const released = new Promise<void>((resolve) => (release = resolve));
      const held: Middleware = async (ctx, next) => {
        if (ctx.target.endsWith("/schematic/symbol/retrieve")) await released;
        return await next(ctx);
      };
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 400, y: 0 }),
          valve("d", { x: 100, y: 400 }),
          valve("e", { x: 400, y: 300 }),
          valve("f", { x: 400, y: 500 }),
        ],
        [
          pipe("p1", ["a", "2"], ["b", "1"]),
          pipe("q1", ["d", "2"], ["e", "1"]),
          pipe("q2", ["d", "2"], ["f", "1"]),
        ],
        [],
        { editable: false, viewer: createTestClient({ middleware: [held] }) },
      );
      // The render waits for each symbol to draw, so the custom one comes after.
      await client.schematics.dispatch(s.key, [
        schematic.setNode({
          node: {
            key: "c",
            position: { x: 400, y: 200 },
            config: {
              variant: "symbol",
              spec: { type: "custom", key: symbol.key },
              orientation: "left",
            },
          },
        }),
        schematic.addEdge({ edge: pipe("p2", ["a", "2"], ["c", "1"]) }),
      ]);
      await waitFor(() => query('.react-flow__node[data-id="c"]'));
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(sharedOf(await s.stored())).toEqual(["a:2", "d:2"]);
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual(["a:2"]));
      release();
      await waitFor(() => expect(pointsOf("p2").length).toBeGreaterThan(1));
      s.edit();
      s.edit();
      await waitFor(async () => expect(sharedOf(await s.stored())).toEqual([]));
    });

    it("should leave the tees when a person undoes", async () => {
      const s = await convert();
      const converted = await s.stored();
      s.undo();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(await s.stored()).toEqual(converted);
    });

    it("should change nothing when a person edits the schematic again", async () => {
      const s = await convert();
      const converted = await s.stored();
      s.edit();
      s.edit();
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(await s.stored()).toEqual(converted);
    });
  });

  it("should close up the pipe through a deleted symbol", async () => {
    const s = await renderSchematic(
      [
        valve("a", { x: 100, y: 100 }),
        valve("m", { x: 330, y: 100 }),
        valve("b", { x: 600, y: 100 }),
      ],
      [pipe("e1", ["a", "2"], ["m", "1"]), pipe("e2", ["m", "2"], ["b", "1"])],
      ["m"],
    );
    fireEvent.contextMenu(query('.react-flow__node[data-id="m"]'));
    fireEvent.click(
      await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
    );
    await waitFor(async () => {
      const { nodes, edges } = await s.stored();
      expect(nodes.map((n) => n.key).sort()).toEqual(["a", "b"]);
      expect(ends(edges)).toEqual(["a:2>b:1"]);
    });
  });

  describe("change symbol", () => {
    const symbol = (
      builtin: string,
      name: string,
      label: Partial<schematic.LabelConfig> = {},
    ): NewNode => ({
      key: "a",
      name,
      position: { x: 100, y: 100 },
      config: { variant: "symbol", spec: { type: "builtin", name: builtin }, label },
    });
    interface Drawn {
      name: string;
      label?: schematic.LabelConfig;
      side?: location.Location;
    }

    const drawn = async (s: Rendered): Promise<Drawn> => {
      const node = (await s.stored()).nodes.find((n) => n.key === "a");
      if (node == null) throw new Error("the schematic lost its symbol");
      return {
        name: node.name,
        ...(Schematic.Node.isLabeled(node.config) && {
          label: node.config.label,
          side: Schematic.Node.labelSide(node.config),
        }),
      };
    };

    it.each([
      [
        "move a label inside a bubble above a valve",
        symbol("instrument_bubble", "OX-PT-01"),
        "gate_valve",
        { name: "OX-PT-01", side: "top" },
      ],
      [
        "name a transmitter that has its default name after the bubble, with its label inside",
        symbol("pressure_transmitter", "Pressure transmitter"),
        "instrument_bubble",
        { name: "PT 101", side: "center", label: { text: "" } },
      ],
      [
        "keep the own text of a label where it is",
        symbol("pressure_transmitter", "Pressure transmitter", { text: "Chamber" }),
        "instrument_bubble",
        { name: "PT 101", side: "top", label: { text: "Chamber" } },
      ],
      [
        "move a label inside a tank above a valve",
        {
          key: "a",
          name: "TK-1",
          position: { x: 100, y: 100 },
          config: {
            variant: "tank",
            places: { items: [{ item: "label", side: "center" }] },
          },
        } satisfies NewNode,
        "gate_valve",
        { name: "TK-1", side: "top" },
      ],
    ] as const)("should %s", async (_, node, name, expected) => {
      const s = await renderSchematic([node], [], ["a"]);
      await s.change(name);
      await waitFor(async () => expect(await drawn(s)).toMatchObject(expected));
    });

    it("should keep the config of a symbol that stays the same", async () => {
      const node = symbol("vent", "Vent");
      const scaled = { ...node, config: { ...node.config, scale: 1.5 } } as NewNode;
      const s = await renderSchematic([scaled], [], ["a"]);
      const before = await s.stored();
      await s.change("vent");
      await s.change("flange");
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ scale: 1 }),
      );
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toEqual(before.nodes));
    });

    it("should take the symbol and its name back in one undo", async () => {
      const s = await renderSchematic([symbol("gate_valve", "Gate valve")], [], ["a"]);
      await s.change("solenoid_valve");
      await waitFor(async () =>
        expect(await drawn(s)).toMatchObject({ name: "Solenoid" }),
      );
      s.undo();
      await waitFor(async () => {
        const [node] = (await s.stored()).nodes;
        expect(node).toMatchObject({
          name: "Gate valve",
          config: { spec: { name: "gate_valve" } },
        });
      });
    });
  });

  describe("flip", () => {
    it("should flip a valve in place, keep its line where it was, and undo in one step", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("ab", ["a", "2"], ["b", "1"])],
        ["a"],
      );
      const outlet = port("a", "2");
      const [start] = pointsOf("ab");
      await s.flip("x");
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.find((n) => n.key === "a")?.config).toMatchObject({
          mirrored: true,
          orientation: "left",
        });
        expect(ends(edges)).toEqual(["a:1>b:1"]);
      });
      // The inlet now sits where the outlet was, and the line still starts there.
      await waitFor(() => {
        expect(near(port("a", "1"), outlet)).toBe(true);
        expect(near(pointsOf("ab")[0], start)).toBe(true);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        expect(nodes.find((n) => n.key === "a")?.config).toMatchObject({
          mirrored: false,
        });
        expect(ends(edges)).toEqual(["a:2>b:1"]);
      });
    });
  });
});
