// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { location, sleep, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { Schematic } from "@/schematic";
import {
  body,
  boxDrag,
  boxSelect,
  center,
  click,
  client,
  drag,
  ends,
  FRAME,
  frame,
  glide,
  GROUPED,
  junction,
  midpoint,
  near,
  type NewEdge,
  type NewNode,
  pipe,
  port,
  press,
  query,
  type Rendered,
  renderSchematic,
  rightClick,
  selectedKeys,
  step,
  tap,
  toFlow,
  valve,
  viewOf,
  zoomOut,
} from "@/schematic/editing/testutil";
import { Tube } from "@/schematic/tube";

/** controlClick clicks with Control held, which the zoom mode takes as a fit. */
const controlClick = async (at: xy.XY): Promise<void> => {
  await step("pointermove", at, 0);
  fireEvent.keyDown(document, { key: "Control", code: "ControlLeft" });
  await tap(at, { ctrlKey: true });
  fireEvent.keyUp(document, { key: "Control", code: "ControlLeft" });
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("symbol bounds", () => {
    const at = '.react-flow__node[data-id="a"]';
    const control = (corner: string): Element =>
      query(`${at} .react-flow__resize-control.${corner}`);
    const grip = (corner: string): xy.XY => center(control(corner));
    const symbol = (
      name: string,
      orientation: location.Outer = "left",
      scale = 1,
      mirrored = false,
    ): NewNode => ({
      key: "a",
      position: { x: 200, y: 180 },
      config: {
        variant: "symbol",
        spec: { type: "builtin", name },
        orientation,
        scale,
        mirrored,
      },
    });

    it.each(["pressure_transmitter", "flowmeter_turbine"])(
      "should pass a press through the empty half below a %s",
      async (name) => {
        await renderSchematic([symbol(name)]);
        const drawing = query(`${at} .pluto-symbol__drawing`).getBoundingClientRect();
        const hit = (y: number) =>
          document.elementFromPoint(drawing.x + drawing.width / 2, y)?.closest(at);
        expect(hit(drawing.bottom - 5)).toBeNull();
        expect(hit(drawing.top + 8)).toBeTruthy();
        await tap(center(query(`${at} .pluto-grid__bounds`)));
        expect(selectedKeys()).toEqual(["a"]);
        expect(hit(drawing.bottom - 5)).toBeNull();
      },
    );

    it("should keep the full box when a transmitter becomes a custom symbol", async () => {
      const data = Schematic.Node.BUILTINS.get("pressure_transmitter");
      assert(data != null);
      const { key } = await client.schematics.symbols.create({
        name: `transmitter_${uuid.create()}`,
        data,
      });
      await renderSchematic(
        [
          {
            key: "a",
            position: { x: 100, y: 100 },
            config: { variant: "symbol", spec: { type: "custom", key } },
          },
        ],
        [],
        ["a"],
      );
      const drawing = query(`${at} .pluto-symbol__drawing`).getBoundingClientRect();
      expect(Math.abs(grip("bottom.right").y - drawing.bottom)).toBeLessThan(2);
    });

    it.each(["ball_valve_manual", "check_valve"])(
      "should take a press in the %s frame while editing",
      async (name) => {
        await renderSchematic([symbol(name)]);
        const node = query(at).getBoundingClientRect();
        await tap({ x: node.left + 3, y: node.top + 3 });
        expect(selectedKeys()).toEqual(["a"]);
      },
    );

    it("should place the lower grips beside the bare impulse tubes", async () => {
      await renderSchematic([symbol("differential_pressure_transmitter")], [], ["a"]);
      const bottom = grip("bottom.right").y;
      expect(bottom - port("a", "2").y).toBeLessThan(4);
    });

    it.each([
      ["left", 1, false, 2, 0],
      ["left", 1, false, 1, 4],
      ["left", 1, false, 4, 4],
      ["right", 0.6, true, 4, 4],
      ["bottom", 1, false, 2, 2],
      ["top", 0.6, true, 4, 1],
      ["bottom", 0.35, false, 0, 4],
    ] as const)(
      "should match separate differential ports (%s, %s, mirror %s, widths %s/%s)",
      async (orientation, scale, mirrored, first, second) => {
        const node = symbol(
          "differential_pressure_transmitter",
          orientation,
          scale,
          mirrored,
        );
        const upright = orientation === "top" || orientation === "bottom";
        const around = (offset: number): xy.XY =>
          upright
            ? { x: 201 + 54 * scale, y: 181 + 20.7 * scale + offset }
            : { x: 201 + 20.7 * scale + offset, y: 181 + 54 * scale };
        const line = (strokeWidth: number): Partial<schematic.EdgeConfig> =>
          strokeWidth === 0 ? { variant: "connection" } : { strokeWidth };
        await renderSchematic(
          [node, junction("b", around(-90)), junction("c", around(90))],
          [
            pipe("first", ["b", upright ? "3" : "2"], ["a", "1"], line(first)),
            pipe("second", ["a", "2"], ["c", upright ? "4" : "1"], line(second)),
          ],
        );
        // The visible pipe can extend past the route used for picking the edge.
        const cores = document.querySelectorAll<SVGPathElement>(".pluto-lines__core");
        expect(cores).toHaveLength(Number(first > 0) + Number(second > 0));
        const wall = query(`${at} .pluto--solid`);
        const bore = query(`${at} .pluto-sensor__tube`).nextElementSibling;
        assert(wall instanceof SVGPathElement && bore instanceof SVGPathElement);
        for (const [i, width] of [first, second].entries()) {
          if (width === 0) continue;
          const handle = port("a", String(i + 1));
          const core = Array.from(cores).find((path) => {
            const matrix = path.getScreenCTM();
            assert(matrix != null);
            return [0, path.getTotalLength()].some((length) =>
              near(path.getPointAtLength(length).matrixTransform(matrix), handle),
            );
          });
          assert(core != null);
          const half = Number(core.getAttribute("stroke-width")) / 2;
          for (const [path, radius] of [
            [wall, half + Tube.WALL],
            [bore, half],
          ] as const) {
            const inverse = path.getScreenCTM()?.inverse();
            for (const sign of [-1, 1]) {
              const inside = (depth: number): boolean => {
                const x = handle.x + (upright ? sign * depth : 0);
                const y = handle.y + (upright ? 0 : sign * depth);
                return path.isPointInFill(new DOMPoint(x, y).matrixTransform(inverse));
              };
              expect(inside(radius - 0.2)).toBe(true);
              expect(inside(radius + 0.2)).toBe(false);
            }
          }
        }
      },
    );

    const resize = async (
      s: Rendered,
      node: NewNode,
      scale: number,
      moving: string,
      fixed: string,
    ): Promise<void> => {
      const before = grip(fixed);
      const from = grip(moving);
      expect(document.elementFromPoint(from.x, from.y)).toBe(control(moving));
      const shrink = moving === "line.bottom";
      const axis = shrink ? "y" : "x";
      const delta = shrink
        ? { x: 0, y: -24 }
        : { x: moving.endsWith("right") ? 24 : -24, y: 0 };
      const half = xy.translate(from, xy.scale(delta, 0.5));
      const to = xy.translate(from, delta);
      const expectGrips = (at: xy.XY): void => {
        expect(Math.abs(grip(moving)[axis] - at[axis])).toBeLessThan(1.5);
        expect(xy.distance(grip(fixed), before)).toBeLessThan(0.1);
      };
      await step("pointerdown", from, 1);
      await step("pointermove", half, 1);
      expectGrips(half);
      await glide(half, to, 1);
      expectGrips(to);
      await step("pointerup", to, 0);
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).not.toMatchObject({ scale }),
      );
      s.undo();
      await waitFor(async () => {
        const restored = (await s.stored()).nodes[0];
        expect(restored.config).toMatchObject({ scale });
        expect(restored.position).toEqual(node.position);
      });
    };

    it.each([
      [
        "differential_pressure_transmitter",
        "left",
        1,
        false,
        "bottom.right",
        "top.left",
      ],
      [
        "differential_pressure_transmitter",
        "bottom",
        1,
        true,
        "top.left",
        "bottom.right",
      ],
      [
        "differential_pressure_transmitter",
        "right",
        1.25,
        false,
        "line.bottom",
        "top.left",
      ],
      ["flame_arrestor", "left", 1, false, "bottom.right", "top.left"],
      ["flowmeter_turbine", "left", 0.5, false, "top.left", "bottom.right"],
      ["flowmeter_venturi", "top", 0.35, true, "top.right", "bottom.left"],
    ] as const)(
      "should hold the opposite grip on a connected %s facing %s at scale %s",
      async (name, orientation, scale, mirrored, moving, fixed) => {
        const node = symbol(name, orientation, scale, mirrored);
        const s = await renderSchematic(
          [node, valve("b", { x: 50, y: 210 })],
          [pipe("p", ["b", "2"], ["a", "1"], { strokeWidth: 2 })],
          ["a"],
        );
        await resize(s, node, scale, moving, fixed);
      },
    );

    it.each([
      ["pressure_transmitter", "left", 1, false, "top.left", "bottom.right"],
      ["pressure_transmitter", "bottom", 1.5, true, "bottom.left", "top.right"],
      ["flowmeter_turbine", "top", 1.25, true, "top.right", "bottom.left"],
      ["ball_valve_manual", "right", 0.85, false, "bottom.right", "top.left"],
    ] as const)(
      "should fit the grips to %s facing %s at scale %s and hold the opposite corner",
      async (name, orientation, scale, mirrored, moving, fixed) => {
        const node = symbol(name, orientation, scale, mirrored);
        const s = await renderSchematic([node], [], ["a"]);
        const rect = query(`${at} .pluto-symbol__drawing > g`).getBoundingClientRect();
        const first = grip("top.left");
        const last = grip("bottom.right");
        // The tap stops at the wall, but the pipe runs through the transmitter.
        const axis = xy.scale(xy.translate(port("a", "1"), port("a", "2")), 0.5);
        const half = 5 * scale;
        for (const gap of [
          Math.min(rect.left, axis.x - half) - first.x,
          Math.min(rect.top, axis.y - half) - first.y,
          last.x - Math.max(rect.right, axis.x + half),
          last.y - Math.max(rect.bottom, axis.y + half),
        ]) {
          expect(gap).toBeGreaterThanOrEqual(-1);
          expect(gap).toBeLessThan(5 * scale);
        }
        await resize(s, node, scale, moving, fixed);
      },
    );
  });

  describe("selection clicks", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 300, y: 100 })];

    it("should keep only the item a click in the box lands on", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a"]);
      expect(document.querySelector(".react-flow__nodesselection-rect")).toBeNull();
    });

    it("should take an item out of the box on a Shift-click", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(body("b"), { shiftKey: true });
      expect(selectedKeys()).toEqual(["a"]);
    });

    it("should show edit controls only while one item is selected", async () => {
      const controls = (): number =>
        document.querySelectorAll(
          [
            ".react-flow__resize-control",
            ".pluto-grid__rotate",
            `[${Schematic.Edge.Segmented.PART_ATTRIBUTE}]`,
            `[${Schematic.Edge.Segmented.END_ATTRIBUTE}]`,
          ].join(","),
        ).length;
      const e = pipe("e", ["a", "2"], ["b", "1"]);
      await renderSchematic(NODES, [e], ["a", "b", "e"]);
      expect(selectedKeys()).toEqual(["a", "b", "e"]);
      expect(controls()).toBe(0);
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a"]);
      expect(controls()).toBeGreaterThan(0);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
      expect(controls()).toBeGreaterThan(0);
    });

    it("should take no press beside a valve's drawing, in its box, while viewing", async () => {
      await renderSchematic(NODES, [], [], { editable: false });
      const node = query(`.react-flow__node[data-id="a"]`).getBoundingClientRect();
      const drawn = query(
        `.react-flow__node[data-id="a"] .pluto-custom-drawing__frame > svg`,
      ).getBoundingClientRect();
      // The valve on the default pipe draws inside its box, which keeps its old size.
      expect(drawn.left - node.left).toBeGreaterThan(6);
      expect(drawn.top - node.top).toBeGreaterThan(6);
      const hitAt = (x: number, y: number): Element | null | undefined =>
        document.elementFromPoint(x, y)?.closest(".react-flow__node");
      expect(hitAt(node.left + 3, node.top + 3)).toBeNull();
      expect(
        hitAt(drawn.left + drawn.width / 2, drawn.top + drawn.height / 2),
      ).not.toBeNull();
    });

    it("should select a valve on a press on its drawing and click it never", async () => {
      // A shut valve on a local value, which a click would open.
      const shut: NewNode = {
        key: "a",
        position: { x: 100, y: 100 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "valve" },
          orientation: "left",
          states: [{ key: "active", source: { type: "local", value: 0 } }],
        },
      };
      await renderSchematic([shut]);
      const at = `.react-flow__node[data-id="a"]`;
      const drawn = query(
        `${at} .pluto-custom-drawing__frame > svg`,
      ).getBoundingClientRect();
      const fill = (): string =>
        getComputedStyle(query(`${at} .pluto-valve__body`)).fill;
      const before = fill();
      await tap({ x: drawn.left + drawn.width / 2, y: drawn.top + drawn.height / 2 });
      expect(selectedKeys()).toEqual(["a"]);
      await act(async () => await frame());
      expect(fill()).toBe(before);
    });

    it("should clear the selection on a click of empty space in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await tap(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(selectedKeys()).toEqual([]);
    });

    it("should keep only a selected pipe that lies over a group box", async () => {
      await renderSchematic(GROUPED, [pipe("e", ["a", "2"], ["b", "1"])]);
      // With no box, a first click takes the group, and a second takes its pipe.
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["a", "b", "e", "g"]);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
      await boxSelect("a", "d", ["a", "b", "d", "e", "g"]);
      await tap(midpoint("e"));
      expect(selectedKeys()).toEqual(["e"]);
    });

    it("should clear the selection on a click in the empty middle of a frame", async () => {
      await renderSchematic([FRAME, ...NODES], [pipe("e", ["a", "2"], ["b", "1"])]);
      await boxSelect("a", "b", ["a", "b", "e", "f"]);
      const at = xy.translate(midpoint("e"), { x: 0, y: 60 });
      const box = document
        .elementFromPoint(at.x, at.y)
        ?.closest(".react-flow__nodesselection");
      expect(box).not.toBeNull();
      await tap(at);
      expect(selectedKeys()).toEqual([]);
    });

    it("should fit the view on a Control-click of empty canvas", async () => {
      await renderSchematic(NODES);
      const empty = { x: 700, y: 450 };
      const zoomed = await zoomOut(empty);
      await controlClick(empty);
      await waitFor(() => expect(viewOf()).not.toEqual(zoomed));
    });

    it("should keep the view on a Control-click of a symbol in the box", async () => {
      await renderSchematic(NODES);
      const zoomed = await zoomOut({ x: 700, y: 450 });
      await boxSelect("a", "b");
      await controlClick(body("a"));
      await act(async () => await frame());
      expect(viewOf()).toEqual(zoomed);
    });

    it("should fit the view on a Control-click of empty canvas in the box", async () => {
      await renderSchematic(NODES);
      const zoomed = await zoomOut({ x: 700, y: 450 });
      await boxSelect("a", "b");
      await controlClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      await waitFor(() => expect(viewOf()).not.toEqual(zoomed));
    });

    it("should keep only the clicked item of a selection with no box", async () => {
      await renderSchematic(NODES, [], ["a", "b"]);
      await tap(body("b"));
      expect(selectedKeys()).toEqual(["b"]);
    });

    it("should keep the selection on a right-click of a symbol in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await rightClick(body("a"));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["a", "b"]);
    });

    it("should hover the symbol under the pointer in the box", async () => {
      const s = await renderSchematic(NODES);
      await boxSelect("a", "b");
      const at = body("b");
      fireEvent.mouseMove(document.elementFromPoint(at.x, at.y) ?? document.body, {
        clientX: at.x,
        clientY: at.y,
      });
      expect(s.hovered()).toBe("b");
    });

    it("should keep the selection on a right-click of empty space in the box", async () => {
      await renderSchematic(NODES);
      await boxSelect("a", "b");
      await rightClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["a", "b"]);
    });

    it("should select a line in the box that is not in the selection, on a right-click", async () => {
      // The pipe joins two symbols below the box and loops up between a and b.
      await renderSchematic(
        [...NODES, valve("c", { x: 100, y: 300 }), valve("d", { x: 300, y: 300 })],
        [
          pipe("p", ["c", "2"], ["d", "1"], {
            bends: [
              { x: 220, y: 318 },
              { x: 220, y: 118 },
              { x: 250, y: 118 },
              { x: 250, y: 318 },
            ],
          }),
        ],
      );
      await boxSelect("a", "b");
      await rightClick(xy.scale(xy.translate(body("a"), body("b")), 0.5));
      expect(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["p"]);
    });
  });

  describe("small symbol", () => {
    const small = (key: string, position: xy.XY, name: string): NewNode => ({
      key,
      position,
      config: {
        variant: "symbol",
        spec: { type: "builtin", name },
        orientation: "left",
      },
    });

    /** render draws a small symbol between two valves at about half size, where the
     * press areas of its ports are the largest beside it. */
    const render = async (
      name = "filter",
      edges: NewEdge[] = [],
    ): Promise<Rendered> => {
      const s = await renderSchematic(
        [
          valve("a", { x: 0, y: 0 }),
          small("s", { x: 300, y: 200 }, name),
          valve("b", { x: 700, y: 400 }),
        ],
        edges,
      );
      while (zoomOf() > 0.55) await zoomOut(body("s"), 20);
      return s;
    };

    const zoomOf = (): number => new DOMMatrix(viewOf()).a;

    describe.each(["filter", "orifice", "strainer"])("%s", (name) => {
      it("should select on a click in its middle", async () => {
        await render(name);
        await tap(body("s"));
        await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
      });

      it("should move on a drag from its middle", async () => {
        const s = await render(name);
        const from = body("s");
        await drag(from, xy.translate(from, { x: 60, y: 40 }));
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(nodes.find((n) => n.key === "s")?.position.x).toBeGreaterThan(350);
          expect(edges).toHaveLength(0);
        });
      });
    });

    it("should select on a click on a free port", async () => {
      await render();
      await tap(port("s", "2"));
      await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
    });

    it("should select on a click on a free port that moves 3 px", async () => {
      await render();
      const at = port("s", "2");
      const to = xy.translate(at, { x: 3, y: 0 });
      await step("pointerdown", at, 1);
      await step("pointermove", to, 1);
      await step("pointerup", to, 0);
      fireEvent.click(query(`.react-flow__node[data-id="s"] .react-flow__handle`), {
        clientX: to.x,
        clientY: to.y,
      });
      await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
    });

    it("should take a press on a port up to 3 px of the drawing into it", async () => {
      await render();
      const { x, y } = port("s", "2");
      const onPort = (inward: number): boolean =>
        document
          .elementFromPoint(x - inward * zoomOf(), y)
          ?.closest(".react-flow__handle") != null;
      expect(onPort(2)).toBe(true);
      expect(onPort(5)).toBe(false);
    });

    it("should select on a click on a port in use", async () => {
      await render("filter", [pipe("p", ["a", "2"], ["s", "1"])]);
      await tap(port("s", "1"));
      await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
    });

    it("should delete it after a click on a port in use", async () => {
      const s = await render("filter", [pipe("p", ["a", "2"], ["s", "1"])]);
      await tap(port("s", "1"));
      await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
      await press("Delete");
      await waitFor(async () =>
        expect((await s.stored()).nodes.map(({ key }) => key).sort()).toEqual([
          "a",
          "b",
        ]),
      );
    });

    it("should keep only the symbol whose port is clicked in a selection", async () => {
      await render("filter", [pipe("p", ["a", "2"], ["s", "1"])]);
      fireEvent.keyDown(document, { key: "Shift", code: "ShiftLeft" });
      await tap(body("b"), { shiftKey: true });
      await tap(port("s", "1"), { shiftKey: true });
      fireEvent.keyUp(document, { key: "Shift", code: "ShiftLeft" });
      await waitFor(() => expect(selectedKeys()).toEqual(["b", "s"]));
      await tap(port("s", "1"));
      await waitFor(() => expect(selectedKeys()).toEqual(["s"]));
    });

    it("should draw no pipe from a click on one port and then another", async () => {
      const s = await render();
      await tap(port("s", "2"));
      await tap(port("b", "1"));
      await waitFor(() => expect(selectedKeys()).toEqual(["b"]));
      expect((await s.stored()).edges).toHaveLength(0);
    });

    it("should draw a pipe on a drag from beside its port", async () => {
      const s = await render();
      const from = xy.translate(port("s", "2"), { x: 5, y: 0 });
      const bend = xy.translate(from, { x: 40, y: 0 });
      await drag(from, bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["s:2>b:1"]),
      );
    });
  });

  describe("valve that a click would open", () => {
    const VALVE = `.react-flow__node[data-id="s"]`;

    /** render draws a shut valve on a local value, with a pipe on its first port. */
    const render = async (
      config: Partial<schematic.SymbolNodeConfig> = {},
      node: Partial<NewNode> = {},
    ): Promise<Rendered> =>
      await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          {
            key: "s",
            position: { x: 400, y: 100 },
            ...node,
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              orientation: "left",
              states: [{ key: "active", source: { type: "local", value: 0 } }],
              ...config,
            },
          },
        ],
        [pipe("p", ["a", "2"], ["s", "1"])],
      );

    /** expectShut checks that the valve is as shut as it was before act. */
    const expectShut = async (s: Rendered, act: () => Promise<void>): Promise<void> => {
      const fill = (): string =>
        getComputedStyle(query(`${VALVE} .pluto-valve__body`)).fill;
      const before = fill();
      await act();
      await step("pointermove", { x: 700, y: 450 }, 0);
      expect(fill()).toBe(before);
      const { nodes } = await s.stored();
      expect(nodes.find(({ key }) => key === "s")?.config).toMatchObject({
        states: [{ key: "active", source: { type: "local", value: 0 } }],
      });
    };

    it.each([
      { name: "a free port", param: "2" },
      { name: "a port in use", param: "1" },
    ])("should stay shut on a click on $name", async ({ param }) => {
      const s = await render();
      await expectShut(s, async () => await tap(port("s", param)));
      expect(selectedKeys()).toEqual(["s"]);
    });

    it("should stay shut on a click on a port while it is locked", async () => {
      const s = await render({}, { locked: true });
      await expectShut(s, async () => await tap(port("s", "2")));
      expect(selectedKeys()).toEqual([]);
    });

    it("should stay shut on a press held on a port", async () => {
      const s = await render({ onClickDelay: 50 });
      await expectShut(s, async () => {
        await step("pointerdown", port("s", "2"), 1);
        await act(async () => await sleep.sleep(TimeSpan.milliseconds(150)));
        await step("pointerup", port("s", "2"), 0);
      });
    });
  });

  describe("off-page reference", () => {
    it.each(location.OUTER_LOCATIONS)(
      "should take a press beside its ports, not inside it, when it points %s",
      async (orientation) => {
        await renderSchematic([
          {
            key: "r",
            position: { x: 300, y: 300 },
            config: { variant: "off_page_reference", orientation },
          },
        ]);
        const middle = body("r");
        for (const param of ["1", "2"]) {
          const at = port("r", param);
          const out = xy.scale(xy.sub(at, middle), 1 / xy.distance(at, middle));
          const onPort = (outward: number): boolean => {
            const p = xy.translate(at, xy.scale(out, outward));
            return (
              document.elementFromPoint(p.x, p.y)?.closest(".react-flow__handle") !=
              null
            );
          };
          expect(onPort(5)).toBe(true);
          expect(onPort(-5)).toBe(false);
        }
      },
    );
  });

  describe("box around one symbol", () => {
    it("should draw a pipe from a port of the symbol", async () => {
      const s = await renderSchematic([
        valve("a", { x: 100, y: 100 }),
        valve("b", { x: 500, y: 300 }),
      ]);
      await boxSelect("a");
      const from = port("a", "2");
      const bend = xy.translate(from, { x: 150, y: 0 });
      await drag(from, bend);
      await glide(bend, port("b", "1"), 0);
      await click(port("b", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>b:1"]),
      );
    });

    it("should resize the symbol from its corner", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic([
        {
          key: "t",
          position: { x: 100, y: 100 },
          config: { variant: "tank", dimensions },
        },
      ]);
      await boxSelect("t");
      const from = center(
        query(
          `.react-flow__node[data-id="t"] .react-flow__resize-control.bottom.right`,
        ),
      );
      await drag(from, xy.translate(from, { x: 60, y: 60 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).not.toMatchObject({ dimensions });
      });
    });

    it("should move the symbol on an arrow key", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })]);
      await boxSelect("a");
      await press("ArrowRight");
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].position.x).toBeGreaterThan(100);
      });
    });
  });

  describe("lock", () => {
    const NODES: NewNode[] = [
      valve("a", { x: 100, y: 100 }),
      { ...valve("c", { x: 400, y: 300 }), locked: true },
    ];

    it("should take back a lock of the selection in one undo step", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [],
        ["a", "b"],
      );
      const lockOf = async (): Promise<boolean[]> =>
        (await s.stored()).nodes.map((n) => n.locked === true);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Lock/, hidden: true }),
      );
      await waitFor(async () => expect(await lockOf()).toEqual([true, true]));
      s.undo();
      await waitFor(async () => expect(await lockOf()).toEqual([false, false]));
    });

    it("should let a press through a locked symbol, so a box selection starts on it", async () => {
      await renderSchematic(NODES);
      const at = body("c");
      expect(
        document.elementFromPoint(at.x, at.y)?.closest(".react-flow__node"),
      ).toBeNull();
      await boxDrag(at, { x: 60, y: 60 });
      await waitFor(() => expect(selectedKeys()).toEqual(["a"]));
      expect(toFlow(body("c"))).toEqual(toFlow(at));
    });

    it("should select a locked symbol on a right click and offer to unlock it", async () => {
      await renderSchematic(NODES);
      const at = body("c");
      fireEvent.contextMenu(document.elementFromPoint(at.x, at.y) ?? document.body, {
        clientX: at.x,
        clientY: at.y,
      });
      expect(
        await screen.findByRole("menuitem", { name: /^Unlock/, hidden: true }),
      ).toBeTruthy();
      expect(selectedKeys()).toEqual(["c"]);
      expect(
        screen.queryByRole("menuitem", { name: /^Delete/, hidden: true }),
      ).toBeNull();
    });

    it("should not select a locked symbol on a click on its port", async () => {
      await renderSchematic(NODES);
      await tap(body("a"));
      await waitFor(() => expect(selectedKeys()).toEqual(["a"]));
      await tap(port("c", "1"));
      await act(frame);
      expect(selectedKeys()).not.toContain("c");
    });

    it("should start and end a line on the ports of a locked symbol", async () => {
      const s = await renderSchematic(NODES);
      const into = port("a", "2");
      const bend = xy.translate(into, { x: 150, y: 0 });
      await drag(into, bend);
      await glide(bend, port("c", "1"), 0);
      await click(port("c", "1"));
      const out = port("c", "2");
      const next = xy.translate(out, { x: 60, y: 0 });
      await drag(out, next);
      await glide(next, port("a", "1"), 0);
      await click(port("a", "1"));
      await waitFor(async () =>
        expect(ends((await s.stored()).edges)).toEqual(["a:2>c:1", "c:2>a:1"]),
      );
    });
  });
});
