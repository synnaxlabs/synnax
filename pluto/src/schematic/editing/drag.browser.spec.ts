// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { height } from "@synnaxlabs/lyra/styletest";
import { sleep, TimeSpan, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import {
  body,
  boxSelect,
  center,
  client,
  drag,
  glide,
  grab,
  junction,
  type Keys,
  near,
  type NewNode,
  pausedDrag,
  pipe,
  pointsIn,
  pointsOf,
  port,
  press,
  query,
  type Rendered,
  renderSchematic,
  step,
  tank,
  tap,
  toFlow,
  toScreen,
  valve,
  zoomOut,
} from "@/schematic/editing/testutil";
import { Diagram } from "@/vis/diagram";

/** resizeTo checks the live measurement and returns its height on screen. */
const resizeTo = async (from: xy.XY, to: xy.XY, label: string): Promise<number> => {
  await step("pointerdown", from, 1);
  await glide(from, to, 1);
  const tip = screen.getByRole("tooltip");
  expect(tip.textContent).toBe(label);
  expect(getComputedStyle(tip).pointerEvents).toBe("none");
  const h = height(tip);
  expect(h).toBeGreaterThan(0);
  await step("pointerup", to, 0);
  expect(screen.queryByRole("tooltip")).toBeNull();
  return h;
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("snap", () => {
    const HANDLES: Diagram.snap.State = { disabled: false, mode: "handles" };
    const PARTNER: Diagram.snap.State = { disabled: false, mode: "partner" };
    const BOX: Diagram.snap.State = { disabled: false, mode: "box" };

    const onGrid = (v: number): boolean => {
      const cells = v / Diagram.snap.GRID;
      return Math.abs(cells - Math.round(cells)) < 1e-3;
    };

    const positionOf = async (s: Rendered, key: string): Promise<xy.XY> => {
      const n = (await s.stored()).nodes.find((n) => n.key === key);
      if (n == null) throw new Error(`no node ${key}`);
      return n.position;
    };

    const CONTROL: Keys = { ctrlKey: true };

    // A held key sets its own flag on its press, and on each event until its release.
    const hold = (key: "Control" | "Shift", keys: Keys): void =>
      void fireEvent.keyDown(window, { key, code: `${key}Left`, ...keys });

    const release = (key: "Control" | "Shift"): void =>
      void fireEvent.keyUp(window, { key, code: `${key}Left` });

    it("should put a side port on the grid and the box corner on the other axis", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], [], {
        snap: HANDLES,
      });
      const from = body("a");
      await drag(from, xy.translate(from, { x: 17, y: 23 }));
      await waitFor(async () => {
        const { x } = await positionOf(s, "a");
        expect(x).not.toBe(100);
        expect(onGrid(x)).toBe(true);
      });
      expect(onGrid(toFlow(port("a", "1")).y)).toBe(true);
    });

    it("should move freely while Command is held", async () => {
      const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], [], {
        snap: HANDLES,
      });
      const from = body("a");
      const before = toFlow(from);
      hold("Control", CONTROL);
      await drag(from, xy.translate(from, { x: 17, y: 23 }), CONTROL);
      release("Control");
      const moved = xy.sub(toFlow(body("a")), before);
      expect(onGrid(100 + moved.x)).toBe(false);
      await waitFor(async () => {
        const { x, y } = await positionOf(s, "a");
        expect(x).toBeCloseTo(100 + moved.x);
        expect(y).toBeCloseTo(100 + moved.y);
      });
    });

    it("should line a port up with the port at the other end of its pipe", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
        [pipe("e", ["a", "2"], ["b", "1"])],
        [],
        { snap: PARTNER },
      );
      const target = toFlow(port("a", "2")).y;
      const from = body("b");
      // 4 px off the line through the partner port, in diagram pixels.
      const zoom = new DOMMatrix(
        getComputedStyle(query(".react-flow__viewport")).transform,
      ).a;
      const to = {
        x: from.x,
        y: from.y + port("a", "2").y - port("b", "1").y + 4 * zoom,
      };
      await step("pointerdown", from, 1);
      // The diagram starts a drag once the pointer moves 5 px, and measures the drag
      // from there.
      const lead = { x: 0, y: 6 };
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), xy.translate(to, lead), 1);
      // The guide runs through the partner port, out to the moved one.
      const guide = query(".pluto-diagram__snap-guide--x").getBoundingClientRect();
      expect(Math.abs(guide.top - port("a", "2").y)).toBeLessThan(1);
      expect(guide.height).toBeLessThan(2);
      // A guide ends at the outer edge of each port.
      expect(Math.abs(guide.left - port("a", "2").x)).toBeLessThan(4);
      expect(Math.abs(guide.right - port("b", "1").x)).toBeLessThan(4);
      await step("pointerup", xy.translate(to, lead), 0);
      expect(document.querySelector(".pluto-diagram__snap-guide--x")).toBeNull();
      expect(toFlow(port("b", "1")).y).toBeCloseTo(target);
      await waitFor(async () => expect((await positionOf(s, "b")).y).not.toBe(300));
    });

    it.each([BOX, HANDLES, PARTNER])(
      "should keep the label of a symbol in place through a drag in $mode mode",
      async (snap) => {
        const s = await renderSchematic(
          [
            valve("a", { x: 100, y: 100 }),
            { ...valve("b", { x: 400, y: 300 }), name: "Main valve" },
          ],
          [pipe("e", ["a", "2"], ["b", "1"])],
          [],
          { snap },
        );
        const LABEL = `.react-flow__node[data-id="b"] .${CSS.BE("symbol", "label")}`;
        await waitFor(() => expect(query(LABEL).textContent).toBe("Main valve"));
        const offset = (): xy.XY =>
          xy.sub(toFlow(center(query(LABEL))), toFlow(port("b", "1")));
        const before = offset();
        const from = body("b");
        const lead = { x: 0, y: 6 };
        // The port of b ends 4 px off the line through the port of a.
        const to = toScreen(
          xy.translate(toFlow(xy.translate(from, lead)), {
            x: 17,
            y: toFlow(port("a", "2")).y - toFlow(port("b", "1")).y + 4,
          }),
        );
        await step("pointerdown", from, 1);
        await step("pointermove", xy.translate(from, lead), 1);
        await glide(xy.translate(from, lead), to, 1);
        const guide = document.querySelector(".pluto-diagram__snap-guide--x");
        expect(guide != null).toBe(snap.mode === "partner");
        expect(xy.distance(offset(), before)).toBeLessThan(0.1);
        await step("pointerup", to, 0);
        await waitFor(async () => {
          const { x } = await positionOf(s, "b");
          expect(x).not.toBe(400);
          expect(onGrid(x)).toBe(true);
        });
        expect(xy.distance(offset(), before)).toBeLessThan(0.1);
      },
    );

    it("should snap through three tees to the far port and keep each pipe straight", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 250, y: 40 }, "bottom"),
          junction("first", { x: 223, y: 160 }),
          junction("middle", { x: 223, y: 240 }),
          junction("last", { x: 219, y: 320 }),
          valve("b", { x: 200, y: 400 }, "bottom"),
          valve("side", { x: 50, y: 220 }),
        ],
        [
          pipe("in", ["a", "2"], ["first", "4"]),
          pipe("one", ["first", "3"], ["middle", "4"]),
          pipe("two", ["last", "4"], ["middle", "3"]),
          pipe("out", ["last", "3"], ["b", "1"]),
          pipe("branch", ["middle", "1"], ["side", "2"]),
        ],
        [],
        { snap: PARTNER },
      );
      const target = toFlow(port("b", "1")).x;
      const from = body("a");
      const lead = { x: -6, y: 0 };
      const to = xy.translate(from, {
        x: port("first", "4").x - port("a", "2").x + lead.x,
        y: 0,
      });
      await step("pointerdown", from, 1);
      await step("pointermove", xy.translate(from, lead), 1);
      await glide(xy.translate(from, lead), to, 1);
      const guide = query(".pluto-diagram__snap-guide--y").getBoundingClientRect();
      expect(Math.abs(guide.left - port("b", "1").x)).toBeLessThan(1);
      expect(Math.abs(guide.bottom - port("b", "1").y)).toBeLessThan(4);
      await step("pointerup", to, 0);
      await waitFor(async () => expect((await positionOf(s, "a")).x).not.toBe(250));
      expect(toFlow(port("a", "2")).x).toBeCloseTo(target, 1);
      expect(await positionOf(s, "b")).toEqual({ x: 200, y: 400 });
      expect(await positionOf(s, "middle")).toEqual({ x: 207, y: 224 });
      for (const key of ["in", "one", "two", "out"]) {
        const points = pointsOf(key);
        expect(points, key).toHaveLength(2);
        for (const p of points) expect(toFlow(p).x, key).toBeCloseTo(target, 1);
      }
    });

    it("should leave a box resized from the top left where the pointer puts it", async () => {
      const s = await renderSchematic(
        [{ key: "b", position: { x: 100, y: 100 }, config: { variant: "box" } }],
        [],
        ["b"],
        { snap: BOX },
      );
      const corner = center(
        query('.react-flow__node[data-id="b"] .react-flow__resize-control.top.left'),
      );
      // A mouse event takes whole pixels, so the pointer travels exactly 13 px, and the
      // view is at zoom 1. The corner keeps the aspect, so the top moves too.
      const from = { x: Math.round(corner.x), y: Math.round(corner.y) };
      await drag(from, xy.translate(from, { x: -13, y: 0 }));
      await waitFor(async () => {
        const { x, y } = await positionOf(s, "b");
        expect(x).toBe(87);
        expect(onGrid(x)).toBe(false);
        expect(y).toBeLessThan(100);
        expect(onGrid(y)).toBe(false);
      });
    });

    it("should leave a line end where the pointer puts it", async () => {
      const s = await renderSchematic(
        [{ key: "l", position: { x: 100, y: 100 }, config: { variant: "line" } }],
        [],
        ["l"],
        { snap: BOX },
      );
      const start = center(
        query('.react-flow__node[data-id="l"] .pluto-line__end[data-index="0"]'),
      );
      // The moved start is the new top left of the line, so the node moves with it.
      const from = { x: Math.round(start.x), y: Math.round(start.y) };
      await resizeTo(from, xy.translate(from, { x: -13, y: -7 }), "Length · 113 px");
      await waitFor(async () =>
        expect(await positionOf(s, "l")).toEqual({ x: 87, y: 93 }),
      );
    });

    describe("arrow keys", () => {
      const nudge = async (
        snap: Diagram.snap.State,
        key: string,
        shift = false,
      ): Promise<number> => {
        const s = await renderSchematic([valve("a", { x: 100, y: 100 })], [], ["a"], {
          snap,
        });
        (query('.react-flow__node[data-id="a"]') as HTMLElement).focus();
        const keys: Keys = { shiftKey: shift };
        if (shift) hold("Shift", keys);
        await press(key, keys);
        if (shift) release("Shift");
        let x = 100;
        await waitFor(async () => {
          x = (await positionOf(s, "a")).x;
          expect(x).not.toBe(100);
        });
        return x;
      };

      it("should move to the next grid line with snapping on", async () => {
        expect(await nudge(HANDLES, "ArrowRight")).toBe(102);
      });

      it("should move 1 px on Shift with snapping on", async () => {
        expect(await nudge(HANDLES, "ArrowLeft", true)).toBe(99);
      });

      it("should move 1 px with snapping off", async () => {
        expect(await nudge({ ...HANDLES, disabled: true }, "ArrowRight")).toBe(101);
      });

      it("should move one grid step on Shift with snapping off", async () => {
        expect(await nudge({ ...HANDLES, disabled: true }, "ArrowRight", true)).toBe(
          106,
        );
      });
    });
  });

  describe("dimension grips", () => {
    const mixer = (key: string, x: number, scale: number): NewNode => ({
      key,
      position: { x, y: 200 },
      config: {
        variant: "symbol",
        spec: { type: "builtin", name: "agitator" },
        scale,
        orientation: "top",
        mirrored: true,
        impellerDiameter: 40,
        shaftLength: 50,
      },
    });
    const grip = (field: string): Element =>
      query(`[data-dimension-node="a"][data-dimension="${field}"]`);

    it("keeps both pipes on the pressure ports through a spacing change and undo", async () => {
      const sensor: NewNode = {
        key: "a",
        position: { x: 300, y: 180 },
        config: {
          variant: "symbol",
          spec: { type: "builtin", name: "differential_pressure_transmitter" },
          orientation: "left",
          portSpacing: 72,
        },
      };
      const s = await renderSchematic(
        [sensor, valve("b", { x: 90, y: 220 }), valve("c", { x: 530, y: 220 })],
        [pipe("l", ["b", "2"], ["a", "1"]), pipe("r", ["a", "2"], ["c", "1"])],
        ["a"],
      );
      const connected = (spacing: number) => {
        const left = port("a", "1");
        const right = port("a", "2");
        expect(right.x - left.x).toBeCloseTo(spacing, 0);
        expect(near(pointsOf("l").at(-1)!, left)).toBe(true);
        expect(near(pointsOf("r")[0], right)).toBe(true);
      };
      await waitFor(() => connected(72));
      await step("pointermove", body("a"), 0);
      const from = center(grip("portSpacing"));
      await glide(body("a"), from, 0);
      const to = { x: from.x + 10, y: from.y };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      connected(92);
      await step("pointerup", to, 0);
      await waitFor(() => connected(92));
      s.undo();
      await waitFor(() => connected(72));
    });

    it("changes only compatible unlocked impellers by the same distance and undoes a paused drag once", async () => {
      const s = await renderSchematic(
        [
          mixer("a", 100, 2),
          mixer("b", 400, 1),
          { ...mixer("c", 600, 1), locked: true },
          valve("v", { x: 800, y: 200 }),
        ],
        [],
        ["a", "b", "c", "v"],
      );
      await step("pointermove", body("a"), 0);
      const from = center(grip("impellerDiameter"));
      const shaft = center(grip("shaftLength"));
      expect(from.x).toBeCloseTo(shaft.x);
      expect(from.y - shaft.y).toBeCloseTo(40);
      fireEvent.pointerOver(grip("impellerDiameter"));
      expect(query('[data-dimension-node="b"]').getAttribute("data-dimension")).toBe(
        "impellerDiameter",
      );
      expect(document.querySelector('[data-dimension-node="c"]')).toBeNull();
      const diameters = async () =>
        (await s.stored()).nodes.map(({ config }) =>
          config.variant === "symbol" ? config.impellerDiameter : undefined,
        );
      await pausedDrag(from, { x: from.x, y: from.y + 20 });
      await waitFor(async () =>
        expect(await diameters()).toEqual([60, 80, 40, undefined]),
      );
      s.undo();
      await waitFor(async () =>
        expect(await diameters()).toEqual([40, 40, 40, undefined]),
      );
    });

    it.each([
      ["paddle_agitator", "impellerHeight", 26, 0, 10, 46],
      ["differential_pressure_transmitter", "portSpacing", 72, 10, 0, 92],
      ["pressure_transmitter", "mountingHeight", 40, 0, -12, 52],
      ["vent_stack", "stackHeight", 160, 0, -20, 180],
      ["immersion_coil", "coilDepth", 90, 0, -6, 78],
      ["immersion_coil", "coilSpan", 70, 9, 0, 88],
    ] as const)(
      "drags the %s %s grip and restores its value with undo",
      async (name, field, value, x, y, expected) => {
        const a: NewNode = {
          key: "a",
          position: { x: 300, y: 180 },
          config: {
            variant: "symbol",
            spec: { type: "builtin", name },
            orientation: "left",
            [field]: value,
          },
        };
        const s = await renderSchematic([a], [], ["a"]);
        await step("pointermove", body("a"), 0);
        const from = center(grip(field));
        await glide(body("a"), from, 0);
        expect(document.elementFromPoint(from.x, from.y)).toBe(grip(field));
        await drag(from, xy.translate(from, { x, y }));
        const stored = async () => (await s.stored()).nodes[0].config;
        await waitFor(async () =>
          expect(await stored()).toMatchObject({ [field]: expected }),
        );
        s.undo();
        await waitFor(async () =>
          expect(await stored()).toEqual(expect.objectContaining({ [field]: value })),
        );
      },
    );

    it("keeps the grip reachable when the shaft extends outside the saved frame", async () => {
      const a = mixer("a", 100, 1);
      if (a.config.variant === "symbol") a.config.shaftLength = 180;
      const s = await renderSchematic([a], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      expect(from.x).toBeGreaterThan(body("a").x + 100);
      await glide(body("a"), from, 0);
      expect(document.elementFromPoint(from.x, from.y)).toBe(grip("shaftLength"));
      await drag(from, { x: from.x - 30, y: from.y });
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 150 }),
      );
    });

    it("resizes a readout from the width that its longest name draws", async () => {
      const { key: enumeration } = await client.enumerations.create({
        name: `names_${uuid.create()}`,
        entries: [
          { key: uuid.create(), name: "Open by hand at the local panel", value: 1 },
        ],
      });
      const node: NewNode = {
        key: "r",
        position: { x: 200, y: 200 },
        config: {
          variant: "readout",
          enumeration,
          inlineSize: 60,
          textStyle: { type: "fixed", size: 27, weight: 400 },
        },
      };
      const s = await renderSchematic([node], [], ["r"]);
      const content = query(".pluto-readout__content") as HTMLElement;
      await waitFor(() => expect(content.offsetWidth).toBeGreaterThan(60));
      const width = content.offsetWidth;
      const from = grab("r", "right");
      const to = xy.translateX(from, 25);
      await drag(from, to);
      const moved = toFlow(to).x - toFlow(from).x;
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({
          inlineSize: Math.round(width + moved),
        }),
      );
    });

    it("keeps room for a full turn when shrinking a coil from its corner", async () => {
      const s = await renderSchematic(
        [
          {
            key: "coil",
            position: { x: 200, y: 200 },
            config: {
              variant: "symbol",
              spec: { type: "builtin", name: "immersion_coil" },
            },
          },
        ],
        [],
        ["coil"],
      );
      const from = grab("coil", "handle.bottom.right");
      await resizeTo(from, xy.translate(from, { x: -112, y: -112 }), "Scale · 28%");
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ scale: 0.28 }),
      );
    });

    it("snaps a scaled shaft to the pixel shown on the grip and undoes exactly", async () => {
      const s = await renderSchematic([mixer("a", 100, 1.25)], [], ["a"]);
      const zoom = new DOMMatrix(await zoomOut(body("a"), 20)).a;
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      const handle = grip("shaftLength");
      expect(handle.getAttribute("title")).toBeNull();
      fireEvent.pointerOver(handle, { pointerType: "mouse" });
      await waitFor(() =>
        expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 63 px"),
      );
      await step("pointerdown", from, 1);
      const to = { x: from.x + 10.2 * zoom, y: from.y };
      await glide(from, to, 1);
      expect(grip("shaftLength")).toBe(handle);
      expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 73 px");
      await step("pointerup", to, 0);
      const shaft = async () => (await s.stored()).nodes[0].config;
      await waitFor(async () =>
        expect(await shaft()).toMatchObject({ shaftLength: 73 / 1.25 }),
      );
      s.undo();
      await waitFor(async () =>
        expect(await shaft()).toMatchObject({ shaftLength: 50 }),
      );
    });

    it.each(["Escape", "pointercancel"])("restores the shaft on %s", async (cancel) => {
      const s = await renderSchematic([mixer("a", 100, 1)], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      fireEvent.pointerOver(grip("shaftLength"), { pointerType: "mouse" });
      await step("pointerdown", from, 1);
      await glide(from, { x: from.x + 20, y: from.y }, 1);
      expect(center(grip("shaftLength")).x).toBeCloseTo(from.x + 20);
      expect(screen.getByRole("tooltip").textContent).toBe("Shaft length · 70 px");
      if (cancel === "Escape") {
        await press("Escape");
        await step("pointerup", { x: from.x + 20, y: from.y }, 0);
      } else fireEvent.pointerCancel(window, { pointerId: 1 });
      await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
      await waitFor(() => expect(center(grip("shaftLength")).x).toBeCloseTo(from.x));
      expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 50 });
    });

    it("restores the shaft when editing ends during the drag", async () => {
      const s = await renderSchematic([mixer("a", 100, 1)], [], ["a"]);
      await step("pointermove", body("a"), 0);
      const from = center(grip("shaftLength"));
      const to = { x: from.x + 20, y: from.y };
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      expect(center(grip("shaftLength")).x).toBeCloseTo(to.x);
      s.edit();
      await glide(to, { x: to.x + 20, y: to.y }, 1);
      await step("pointerup", { x: to.x + 20, y: to.y }, 0);
      expect((await s.stored()).nodes[0].config).toMatchObject({ shaftLength: 50 });
    });
  });

  describe("drag", () => {
    const NODES = [valve("a", { x: 100, y: 100 }), valve("b", { x: 300, y: 100 })];

    it("should take back a drag with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES, [], ["b"]);
      const from = body("b");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")!.position.y).toBeGreaterThan(200);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 300, y: 100 }],
        ]);
      });
    });

    it("reports the clamped field width without the Set button at either zoom", async () => {
      const s = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 250, y: 200 },
            config: { variant: "setpoint", inlineSize: 100 },
          },
        ],
        [],
        ["a"],
      );
      const from = grab("a", "line.right");
      const large = await resizeTo(
        from,
        xy.translate(from, { x: 20, y: 0 }),
        "Width · 120 px",
      );
      await zoomOut(body("a"), 20);
      const zoomed = grab("a", "line.right");
      const small = await resizeTo(
        zoomed,
        xy.translate(zoomed, { x: -130, y: 0 }),
        "Width · 40 px",
      );
      expect(small).toBeCloseTo(large);
      await waitFor(async () =>
        expect((await s.stored()).nodes[0].config).toMatchObject({ inlineSize: 40 }),
      );
    });

    it("should keep a sphere tank square when an edge is dragged", async () => {
      const dimensions = { width: 100, height: 100 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", shape: "sphere", dimensions },
          },
        ],
        [],
        ["t"],
      );
      const from = grab("t", "line.right");
      await drag(from, xy.translate(from, { x: 40, y: 0 }));
      await waitFor(async () => {
        const stored = schematic.tankNodeConfigZ.parse(
          (await s.stored()).nodes[0].config,
        );
        expect(stored.dimensions.width).toBeGreaterThan(dimensions.width);
        expect(stored.dimensions.height).toBe(stored.dimensions.width);
      });
    });

    const HEIGHT = 200;

    // Two tanks of one size: t stands on legs, and u has no supports.
    const renderStanding = async (): Promise<Rendered> => {
      const config = {
        variant: "tank",
        heads: "dished",
        dimensions: { width: 125, height: HEIGHT },
      } as const;
      return await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { ...config, supports: "legs" },
          },
          { key: "u", position: { x: 400, y: 100 }, config },
        ],
        [],
        ["t"],
      );
    };

    it("should keep the bottom of a tank on legs where a tank with none keeps it", async () => {
      const s = await renderStanding();
      // Each top edge passes the tank's least height.
      const from = grab("t", "line.top");
      await resizeTo(from, xy.translate(from, { x: 0, y: 400 }), "125 × 10 px");
      await tap(body("u"));
      await waitFor(() => grab("u", "line.top"));
      const bare = grab("u", "line.top");
      await drag(bare, xy.translate(bare, { x: 0, y: 400 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const bottom = (key: string): number => {
          const node = nodes.find((n) => n.key === key);
          if (node == null) throw new Error(`no ${key}`);
          const { height } = schematic.tankNodeConfigZ.parse(node.config).dimensions;
          expect(height).toBe(10);
          return node.position.y + height;
        };
        expect(bottom("t")).toBe(bottom("u"));
      });
    });

    it("should keep the bottom of a tank on legs when its top left corner keeps its aspect", async () => {
      const s = await renderStanding();
      const corner = (key: string): xy.XY => {
        const c = center(
          query(
            `.react-flow__node[data-id="${key}"] .react-flow__resize-control.top.left`,
          ),
        );
        return { x: Math.round(c.x), y: Math.round(c.y) };
      };
      const from = corner("t");
      await drag(from, xy.translate(from, { x: 40, y: 40 }));
      await tap(body("u"));
      await waitFor(() => corner("u"));
      const bare = corner("u");
      await drag(bare, xy.translate(bare, { x: 40, y: 40 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const bottom = (key: string): number => {
          const node = nodes.find((n) => n.key === key);
          if (node == null) throw new Error(`no ${key}`);
          const { height } = schematic.tankNodeConfigZ.parse(node.config).dimensions;
          expect(height).toBeLessThan(HEIGHT);
          return node.position.y + height;
        };
        expect(Math.abs(bottom("t") - bottom("u"))).toBeLessThan(1);
      });
    });

    it("should take back a resize with a pause in one undo step", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", dimensions },
          },
        ],
        [],
        ["t"],
      );
      const from = center(
        query(
          `.react-flow__node[data-id="t"] .react-flow__resize-control.bottom.right`,
        ),
      );
      await pausedDrag(from, xy.translate(from, { x: 60, y: 60 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).not.toMatchObject({ dimensions });
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes[0].config).toMatchObject({ dimensions });
      });
    });

    it("should end a resize when a lock from another client hides its controls", async () => {
      const dimensions = { width: 100, height: 200 };
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 100, y: 100 },
            config: { variant: "tank", dimensions },
          },
          valve("b", { x: 400, y: 100 }),
        ],
        [],
        ["t"],
      );
      const CONTROL = `.react-flow__node[data-id="t"] .react-flow__resize-control`;
      const from = center(query(`${CONTROL}.bottom.right`));
      const to = xy.translate(from, { x: 60, y: 60 });
      await step("pointerdown", from, 1);
      await glide(from, to, 1);
      const dimensionsOf = async () =>
        schematic.tankNodeConfigZ.parse(
          (await s.stored()).nodes.find((n) => n.key === "t")?.config,
        ).dimensions;
      await waitFor(async () => expect(await dimensionsOf()).not.toEqual(dimensions));
      const resized = await dimensionsOf();
      const remote = createTestClient();
      await remote.schematics.retrieve(s.key);
      await act(async () => {
        await remote.schematics.dispatch(
          s.key,
          schematic.set({ path: ["nodes", "t", "locked"], value: true }),
        );
      });
      await waitFor(() => expect(document.querySelector(CONTROL)).toBeNull());
      // An edit while the pointer is still down, longer after the resize than the
      // window that joins edits, is not part of the resize.
      await act(async () => {
        await sleep.sleep(TimeSpan.milliseconds(600));
        await client.schematics.dispatch(
          s.key,
          schematic.setNodePosition({ key: "b", position: { x: 400, y: 300 } }),
        );
      });
      await step("pointerup", to, 0);
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "b")?.position).toEqual({ x: 400, y: 100 });
      });
      expect(await dimensionsOf()).toEqual(resized);
    });

    it("should take back a drag of a box selection with a pause in one undo step", async () => {
      const s = await renderSchematic(NODES);
      await boxSelect("a", "b");
      const from = body("a");
      await pausedDrag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.every((n) => n.position.y > 200)).toBe(true);
      });
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => [n.key, n.position])).toEqual([
          ["a", { x: 100, y: 100 }],
          ["b", { x: 300, y: 100 }],
        ]);
      });
    });
  });

  it("should carry the corners of a pipe between symbols that move together", async () => {
    const s = await renderSchematic(
      [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 300 })],
      [
        pipe("e", ["a", "2"], ["b", "1"], {
          bends: [
            { x: 300, y: 118 },
            { x: 300, y: 318 },
          ],
        }),
      ],
      ["a", "b"],
    );
    const before = pointsOf("e");
    const from = body("a");
    const to = xy.translate(from, { x: 40, y: 30 });
    await step("pointerdown", from, 1);
    await glide(from, to, 1);
    const moved = xy.sub(body("a"), from);
    expect(moved.x).toBeGreaterThan(0);
    const during = pointsOf("e");
    before.slice(1, -1).forEach((p, i) => {
      expect(during[i + 1].x).toBeCloseTo(p.x + moved.x);
      expect(during[i + 1].y).toBeCloseTo(p.y + moved.y);
    });
    await step("pointerup", to, 0);
    await waitFor(async () => {
      const { nodes, edges } = await s.stored();
      const by = xy.sub(nodes.find((n) => n.key === "a")!.position, { x: 100, y: 100 });
      expect(by).toEqual(moved);
      expect(edges[0].config.bends).toEqual([
        { x: 300 + by.x, y: 118 + by.y },
        { x: 300 + by.x, y: 318 + by.y },
      ]);
    });
  });

  describe("while the pointer moves", () => {
    const NODES: NewNode[] = [
      { key: "g", position: { x: 80, y: 60 }, config: { variant: "group_box" } },
      { ...valve("a", { x: 100, y: 100 }), parent: "g" },
      { ...valve("b", { x: 260, y: 160 }), parent: "g" },
      junction("j", { x: 440, y: 200 }),
      valve("c", { x: 560, y: 300 }),
      tank("t", { x: 560, y: 60 }, { n: { edge: "left", at: 0.5, blind: false } }),
    ];
    const EDGES = [
      pipe("in group", ["a", "2"], ["b", "1"]),
      pipe("out of group", ["b", "2"], ["j", "1"]),
      pipe("tee to valve", ["j", "4"], ["c", "1"]),
      pipe("tee to tank", ["j", "2"], ["t", "n"]),
    ];

    const lineEnd = (key: string): xy.XY => pointsOf(key).slice(-1)[0];

    // The lines at a tee meet in one point, which can leave its center to keep a line
    // straight.
    const end = ({ node, param }: schematic.Handle): xy.XY =>
      node === "j" ? lineEnd("out of group") : port(node, param);

    // The visible line can end short of the handle, as at the face of a tank.
    const DRAWN_REACH = 10;

    /** strays names each line whose press zone or visible line does not end on the
     * symbols it joins, with how far off each one ends. */
    const strays = (): string[] => {
      expect(xy.distance(lineEnd("out of group"), body("j"))).toBeLessThan(DRAWN_REACH);
      const visible = Array.from(
        document.querySelectorAll<SVGPathElement>(`.${CSS.B("lines")} path`),
        pointsIn,
      );
      return EDGES.flatMap(({ key, source, target }) => {
        const [from, to] = [end(source), end(target)];
        const off = (l: xy.XY[]): number =>
          Math.max(xy.distance(l[0], from), xy.distance(l[l.length - 1], to));
        const press = off(pointsOf(key));
        const drawn = Math.min(...visible.map(off));
        if (press < 1 && drawn < DRAWN_REACH) return [];
        return `${key}: press zone ${press} px off, visible line ${drawn} px off`;
      });
    };

    const linesOf = (): xy.XY[][] => EDGES.map(({ key }) => pointsOf(key));

    it.each<[string, string[], () => xy.XY]>([
      ["one symbol", [], () => body("c")],
      ["a group", ["g"], () => body("a")],
      ["two symbols with a line between them", ["j", "c"], () => body("c")],
      ["a tee", ["j"], () => body("j")],
      ["a tank by its corner", ["t"], () => grab("t", "bottom.right")],
    ])("should keep each line on its symbols while %s moves", async (_, keys, grip) => {
      await renderSchematic(NODES, EDGES, keys);
      expect(strays()).toEqual([]);
      const start = grip();
      await step("pointerdown", start, 1);
      const moves = [
        { x: 10, y: 5 },
        { x: 40, y: 20 },
        { x: 40, y: 60 },
        { x: 90, y: 60 },
      ].map((move) => xy.translate(start, move));
      const lines: xy.XY[][][] = [];
      for (const move of moves) {
        await step("pointermove", move, 1);
        expect(strays()).toEqual([]);
        lines.push(linesOf());
      }
      expect(lines[3]).not.toEqual(lines[0]);
      // The lines take the same paths when the symbols come back.
      await step("pointermove", moves[0], 1);
      expect(linesOf()).toEqual(lines[0]);
      await step("pointermove", moves[3], 1);
      await step("pointerup", moves[3], 0);
      expect(strays()).toEqual([]);
    });
  });
});
