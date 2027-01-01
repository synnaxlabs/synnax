// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { color, sleep, TimeSpan, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { Schematic } from "@/schematic";
import {
  body,
  boxDrag,
  center,
  client,
  copyAndPaste,
  drag,
  focusCanvas,
  frame,
  glide,
  type Keys,
  type NewNode,
  pressDuplicate,
  query,
  type Rendered,
  renderSchematic,
  selectedKeys,
  step,
  tap,
  toScreen,
  valve,
} from "@/schematic/editing/testutil";
import { diagram } from "@/vis/diagram/aether";
import { canvasTest } from "@/vis/render/testutil";

const { evenly } = Schematic.Node.GroupBox;

const tee = (position: xy.XY, parent?: string): NewNode => ({
  key: "tee",
  position,
  parent,
  config: { variant: "symbol", spec: { type: "builtin", name: "t_junction" } },
});

const NOZZLES: Record<string, schematic.Nozzle> = {
  "1": { edge: "top", at: 0.5, blind: true },
};

/** tile is a tank 60 by 40 pixels with no name, which takes presses on its body. */
const tile = (key: string, position: xy.XY, parent?: string, height = 40): NewNode => ({
  key,
  position,
  parent,
  config: { variant: "tank", dimensions: { width: 60, height }, nozzles: NOZZLES },
});

type Config = Partial<Extract<NewNode["config"], { variant: "group_box" }>>;

const group = (
  key: string,
  position: xy.XY,
  config: Config = {},
  parent?: string,
): NewNode => ({ key, position, parent, config: { variant: "group_box", ...config } });

const container = (key: string, position: xy.XY, parent?: string): NewNode => ({
  key,
  position,
  parent,
  config: {
    variant: "group_box",
    wall: {
      kind: "sealed",
      outline: { type: "builtin", name: "outline_can" },
      dimensions: { width: 220, height: 260 },
    },
  },
});

const RED = { type: "fixed", value: color.construct("#ff0000") } as const;

const ROW = { type: "row", gap: 10, align: "start" } as const;
const COLUMN = { type: "column", gap: 10, align: "start" } as const;

const AT: xy.XY = { x: 100, y: 100 };

/** row is a group g with three tiles side by side, 10 px apart. */
const row = (config: Config = {}): NewNode[] => {
  const [a, b, c] = placesOf(3);
  return [
    group("g", AT, { layout: ROW, ...config }),
    tile("a", a, "g"),
    tile("b", b, "g"),
    tile("c", c, "g"),
  ];
};

/** SETTLED is longer than the time that an edit waits for the sizes it changes. */
const SETTLED = TimeSpan.milliseconds(700);

/** APART is a pause that ends the wait for the sizes of one edit, and is shorter than
 * the longest wait. */
const APART = TimeSpan.milliseconds(350);

/** NAMED is how far a name of one line and the nozzle below it reach above a tile. */
const NAMED = 58;

/** SIZE is the size of the node of a tile, which has a border of 1 px. */
const SIZE = { width: 62, height: 42 };

/** placesOf returns the places of tiles in a row from AT. */
const placesOf = (count: number, gap = 10, from = AT): xy.XY[] =>
  Array.from({ length: count }, (_, i) =>
    xy.translate(from, { x: i * (SIZE.width + gap), y: 0 }),
  );

const nodesOf = async (s: Rendered): Promise<Record<string, schematic.Node>> =>
  Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n]));

const placeOf = async (s: Rendered): Promise<Record<string, xy.XY>> =>
  Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n.position]));

const expectPlaces = async (
  s: Rendered,
  places: Record<string, xy.XY>,
): Promise<void> =>
  await expect.poll(async () => await placeOf(s)).toMatchObject(places);

const configOf = async (
  s: Rendered,
  key = "g",
): Promise<Schematic.Node.GroupBox.Config> => {
  const { config } = (await nodesOf(s))[key];
  assert(config.variant === "group_box");
  return config;
};

const nodeEl = (key: string): Element => query(`.react-flow__node[data-id="${key}"]`);

/** frameOf returns where the frame of a group draws on the screen. */
const frameOf = (key: string): DOMRect =>
  query(
    `.react-flow__node[data-id="${key}"] .pluto-group-box__frame`,
  ).getBoundingClientRect();

const enter = async (key: string): Promise<void> => {
  await act(async () => void fireEvent.dblClick(nodeEl(key)));
  await expect.poll(selectedKeys).toEqual([key]);
};

/** rename types a name in place of the one that a symbol draws. */
const rename = async (from: string, to: string): Promise<void> => {
  await expect.poll(() => screen.queryByText(from)).not.toBeNull();
  const label = screen.getByText(from);
  fireEvent.doubleClick(label);
  label.innerText = to;
  fireEvent.keyDown(label, { key: "Enter" });
};

/** moved resolves once a part leaves its place, before the wait for its size ends. */
const moved = async (s: Rendered, key: string): Promise<void> => {
  const from = (await placeOf(s))[key];
  const { promise, resolve } = Promise.withResolvers<void>();
  const stop = client.schematics.watch(s.key).onChange((next) => {
    if (next == null || !("nodes" in next)) return;
    const at = next.nodes.find((n) => n.key === key)?.position;
    if (at != null && !xy.equals(at, from)) resolve();
  });
  await promise;
  stop();
};

/** hold presses on a node and moves it, and returns the drop. */
const hold = async (
  key: string,
  by: xy.XY,
  keys: Keys = {},
): Promise<() => Promise<void>> => {
  const from = body(key);
  const to = xy.translate(from, by);
  await step("pointerdown", from, 1, keys);
  await glide(from, to, 1, keys);
  await act(async () => {
    await frame();
    await frame();
  });
  return async () => await step("pointerup", to, 0, keys);
};

const bar = (label: string, i = 0): Element => {
  const bars = document.querySelectorAll(`[aria-label^="${label}"]`);
  assert(bars[i] != null, `no bar ${label} ${i}`);
  return bars[i];
};

const dragBar = async (el: Element, by: xy.XY, keys?: Keys): Promise<void> => {
  const from = center(el);
  await drag(from, xy.translate(from, by), keys);
};

describe("Schematic editing", () => {
  beforeAll(async () => {
    await page.viewport(1200, 1000);
  });

  describe("layouts", () => {
    it("should make room for a part while a person drags it, and place it on the drop", async () => {
      const s = await renderSchematic(row());
      const [first, second, third] = placesOf(3);
      await enter("a");
      const drop = await hold("a", { x: 80, y: 16 });
      // The held part stays under the pointer, and b takes its place.
      await expectPlaces(s, { b: first, c: third });
      const held = (await placeOf(s)).a;
      expect(held.y).toBeGreaterThan(AT.y + 10);
      expect(held.x).toBeGreaterThan(first.x + 60);
      await drop();
      await expectPlaces(s, { b: first, a: second, c: third, g: AT });
      s.undo();
      await expectPlaces(s, { a: first, b: second, c: third });
      s.redo();
      await expectPlaces(s, { b: first, a: second, c: third });
    });

    it("should return a part to its place when a drag ends near it", async () => {
      const s = await renderSchematic(row());
      await enter("b");
      await (
        await hold("b", { x: 6, y: 12 })
      )();
      const [a, b, c] = placesOf(3);
      await expectPlaces(s, { a, b, c });
    });

    it("should keep two parts in order when a person drags them together", async () => {
      const s = await renderSchematic(row());
      await enter("a");
      fireEvent.keyDown(document, { key: "Shift", code: "ShiftLeft" });
      await tap(body("b"), { shiftKey: true });
      fireEvent.keyUp(document, { key: "Shift", code: "ShiftLeft" });
      await waitFor(() => expect(selectedKeys()).toEqual(["a", "b"]));
      const drop = await hold("a", { x: 80, y: 10 });
      const [first, second, third] = placesOf(3);
      await expectPlaces(s, { c: first });
      await drop();
      await expectPlaces(s, { c: first, a: second, b: third });
      s.undo();
      await expectPlaces(s, { a: first, b: second, c: third });
    });

    it("should take in a loose part that a person drags over the group", async () => {
      const s = await renderSchematic([...row(), tile("d", { x: 180, y: 300 })]);
      const drop = await hold("d", { x: 0, y: -220 });
      const [first, second, third, fourth] = placesOf(4);
      await waitFor(async () => expect((await nodesOf(s)).d.parent).toBe("g"));
      await expectPlaces(s, { a: first, b: third, c: fourth });
      await drop();
      await expectPlaces(s, { a: first, d: second, b: third, c: fourth });
      s.undo();
      await waitFor(async () => expect((await nodesOf(s)).d.parent).toBeUndefined());
      await expectPlaces(s, { d: { x: 180, y: 300 }, b: second, c: third });
    });

    it("should let go of a part that a person drags out of the group", async () => {
      const s = await renderSchematic(row());
      await enter("a");
      const drop = await hold("a", { x: 0, y: 200 });
      const [first, second, third] = placesOf(3);
      await waitFor(async () => expect((await nodesOf(s)).a.parent).toBeUndefined());
      // The group keeps its corner, and the parts that stay close the space.
      await expectPlaces(s, { b: first, c: second, g: AT });
      const { a } = await placeOf(s);
      await drop();
      await expectPlaces(s, { a, b: first, c: second });
      s.undo();
      await waitFor(async () => expect((await nodesOf(s)).a.parent).toBe("g"));
      await expectPlaces(s, { a: first, b: second, c: third });
    });

    it("should lay out the groups around a group that takes a part", async () => {
      const inner = { x: AT.x, y: AT.y + SIZE.height + 10 };
      const [left, right] = placesOf(2, 10, inner);
      const below = { x: AT.x, y: inner.y + SIZE.height + 10 };
      const s = await renderSchematic([
        group("outer", AT, { layout: COLUMN }),
        tile("top", AT, "outer"),
        group("inner", inner, { layout: ROW }, "outer"),
        tile("a", left, "inner"),
        tile("b", right, "inner"),
        tile("low", below, "outer"),
        tile("tall", { x: 500, y: 300 }, undefined, 100),
      ]);
      // The drag starts after the first of its steps.
      const to = xy.translate(inner, { x: 45, y: -25 });
      await drag(body("tall"), toScreen(to));
      await waitFor(async () => expect((await nodesOf(s)).tall.parent).toBe("inner"));
      await expectPlaces(s, {
        top: AT,
        inner,
        a: left,
        low: { x: AT.x, y: inner.y + 102 + 10 },
      });
      s.undo();
      await expectPlaces(s, { low: below, b: right, tall: { x: 500, y: 300 } });
    });

    it("should keep its height around a labeled group while a person drags a part", async () => {
      const inner = xy.translate(AT, { x: 72, y: 0 });
      const s = await renderSchematic([
        group("g", AT, { layout: ROW }),
        tile("a", AT, "g", 100),
        group("inner", inner, { label: { text: "Supplies" } }, "g"),
        tile("b", inner, "inner"),
        tile("c", xy.translate(AT, { x: 150, y: 0 }), "g"),
      ]);
      await enter("c");
      const drop = await hold("c", { x: 10, y: 10 });
      await waitFor(async () =>
        expect((await placeOf(s)).inner.y).toBeGreaterThan(AT.y),
      );
      const held = frameOf("g").height;
      expect((await nodesOf(s)).c.parent).toBe("g");
      await drop();
      await waitFor(async () => expect((await placeOf(s)).c.y).toBe(AT.y));
      await act(async () => await frame());
      expect(held).toBeCloseTo(frameOf("g").height, 0);
    });

    const inner = xy.translate(AT, { x: 72, y: 0 });
    it.each<[string, NewNode[]]>([
      ["the parts of a group that draws nothing", []],
      [
        "the parts, and not a tee over them",
        [tee(xy.translate(inner, { x: 20, y: -60 }), "inner")],
      ],
    ])("should line up by %s, in a drag too", async (_, tees) => {
      const s = await renderSchematic([
        group("g", AT, { layout: ROW }),
        tile("a", AT, "g", 150),
        group("inner", inner, { layout: COLUMN }, "g"),
        { ...tile("b", inner, "inner"), name: "Supply" },
        ...tees,
        tile("c", xy.translate(AT, { x: 150, y: 0 }), "g"),
      ]);
      await enter("c");
      const drop = await hold("c", { x: 10, y: 10 });
      const y = AT.y + NAMED;
      await waitFor(async () =>
        expect(await placeOf(s)).toMatchObject({ a: { y }, b: { y } }),
      );
      const held = frameOf("g").height;
      await drop();
      await waitFor(async () => expect((await placeOf(s)).c.y).toBe(y));
      await act(async () => await frame());
      expect(held).toBeCloseTo(frameOf("g").height, 0);
    });

    it("should line up a container by its wall, in a drag too", async () => {
      const wall = xy.translate(AT, { x: 72, y: 0 });
      const s = await renderSchematic([
        group("g", AT, { layout: ROW }),
        { ...tile("a", AT, "g"), name: "Supply" },
        { ...container("vessel", wall, "g"), name: "Vessel" },
        tile("b", xy.translate(wall, { x: 40, y: 40 }), "vessel"),
        tile("c", xy.translate(wall, { x: 230, y: 0 }), "g"),
      ]);
      await enter("c");
      const drop = await hold("c", { x: 10, y: 10 });
      const y = AT.y + NAMED;
      await waitFor(async () =>
        expect(await placeOf(s)).toMatchObject({ a: { y }, vessel: { y } }),
      );
      const held = frameOf("g").height;
      await drop();
      await waitFor(async () => expect((await placeOf(s)).c.y).toBe(y));
      await act(async () => await frame());
      expect(held).toBeCloseTo(frameOf("g").height, 0);
    });

    it("should make room for the name of a container below a part", async () => {
      const below = xy.translate(AT, { x: 0, y: SIZE.height + 10 });
      const s = await renderSchematic([
        group("g", AT, { layout: COLUMN }),
        tile("a", AT, "g"),
        container("vessel", below, "g"),
      ]);
      await client.schematics.dispatch(
        s.key,
        schematic.set({ path: ["nodes", "vessel", "name"], value: "Vessel" }),
      );
      await waitFor(async () =>
        expect((await placeOf(s)).vessel.y).toBeGreaterThan(below.y),
      );
      await act(async () => await frame());
      const name = screen.getByText("Vessel").getBoundingClientRect();
      const gap = name.top - nodeEl("a").getBoundingClientRect().bottom;
      expect(gap).toBeCloseTo(10, 0);
    });

    it("should paste a group with its layout as one undo step", async () => {
      const s = await renderSchematic(
        row({ padding: evenly(8) }),
        [],
        ["a", "b", "c", "g"],
      );
      focusCanvas();
      await copyAndPaste();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(8));
      const { nodes } = await s.stored();
      const copy = nodes.find((n) => n.config.variant === "group_box" && n.key !== "g");
      assert(copy != null);
      expect(copy.config).toMatchObject({ layout: ROW, padding: evenly(8) });
      const parts = nodes.filter((n) => n.parent === copy.key);
      const origin = xy.translate(copy.position, { x: 8, y: 8 });
      expect(parts.map((p) => p.position)).toEqual(placesOf(3, 10, origin));
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(4));
    });

    it("should place a symbol dropped from outside, and undo the add with it", async () => {
      const s = await renderSchematic(row());
      const item = Schematic.createHaulItem({
        key: "new",
        config: {
          variant: "tank",
          label: { hidden: true },
          dimensions: { width: 60, height: 40 },
          nozzles: NOZZLES,
        },
      });
      const [first, second, third, fourth] = placesOf(4);
      await s.haul([item], toScreen({ x: second.x - 5, y: AT.y + 10 }));
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(5));
      const added = (await s.stored()).nodes.at(-1)!.key;
      expect((await nodesOf(s))[added].parent).toBe("g");
      await expectPlaces(s, {
        a: first,
        [added]: second,
        b: third,
        c: fourth,
      });
      await act(async () => await sleep.sleep(SETTLED));
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(4));
      await expectPlaces(s, { a: first, b: second, c: third });
    });

    it("should place a symbol that a click adds, and undo the add with it", async () => {
      const at = { x: 230, y: 200 };
      const [first, second, third] = placesOf(3, 10, at);
      const s = await renderSchematic([
        tile("near", { x: 0, y: 0 }),
        group("g", at, { layout: ROW }),
        tile("a", first, "g"),
        tile("b", second, "g"),
        tile("c", third, "g"),
        tile("far", { x: 600, y: 400 }),
      ]);
      await s.add();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(7));
      await waitFor(async () =>
        expect((await s.stored()).nodes.at(-1)?.parent).toBe("g"),
      );
      const added = (await s.stored()).nodes.at(-1)!.key;
      // The new symbol has a name above it, so the bodies line up under the name.
      await waitFor(async () =>
        expect((await placeOf(s)).a.y).toBeGreaterThan(first.y),
      );
      const { a, c, [added]: put } = await placeOf(s);
      expect([a.x, a.y]).toEqual([first.x, put.y]);
      expect(c.x).toBeGreaterThan(third.x);
      await act(async () => await sleep.sleep(SETTLED));
      s.undo();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(6));
      await expectPlaces(s, { a: first, b: second, c: third });
    });

    it("should lay out the group again after a longer name, as its own undo step", async () => {
      const first = { x: AT.x, y: AT.y + NAMED };
      const second = { x: AT.x, y: first.y + SIZE.height + 10 };
      const s = await renderSchematic([
        group("g", AT, { layout: COLUMN }),
        { ...tile("a", first, "g"), name: "A" },
        tile("b", second, "g"),
      ]);
      await rename("A", "A tank with a name that takes two lines");
      await waitFor(async () =>
        expect((await placeOf(s)).a.y).toBeGreaterThan(first.y + 5),
      );
      const { a, b, g } = await placeOf(s);
      expect(b.y - a.y).toBe(second.y - first.y);
      expect(g).toEqual(AT);
      await act(async () => await sleep.sleep(SETTLED));
      s.undo();
      await expectPlaces(s, { a: first, b: second });
      expect((await nodesOf(s)).a.name).not.toBe("A");
      s.undo();
      await waitFor(async () => expect((await nodesOf(s)).a.name).toBe("A"));
    });

    describe("undo steps", () => {
      const LONG = "A tank with a name that takes two lines";
      const first = { x: AT.x, y: AT.y + NAMED };
      const second = { x: AT.x, y: first.y + SIZE.height + 10 };

      /** named is a column with two tiles, and the first has a name. */
      const named = (): NewNode[] => [
        group("g", AT, { layout: COLUMN }),
        { ...tile("a", first, "g"), name: "A" },
        tile("b", second, "g"),
      ];

      /** render draws the schematic and stops the clock, so a slow machine splits no
       * undo step. Use expect.poll after it, since waitFor needs the clock. */
      const render = async (
        ...args: Parameters<typeof renderSchematic>
      ): Promise<Rendered> => {
        const s = await renderSchematic(...args);
        vi.useFakeTimers({
          toFake: ["setTimeout", "clearTimeout", "Date", "Temporal"],
        });
        onTestFinished(() => void vi.useRealTimers());
        return s;
      };

      /** drawn resolves once the canvas draws an edit and the moves that follow it. */
      const drawn = async (): Promise<void> => {
        for (let i = 0; i < 6; i++) await frame();
      };

      /** pass moves the clock on by the span. */
      const pass = async (span: TimeSpan): Promise<void> =>
        await act(async () => {
          await drawn();
          await vi.advanceTimersByTimeAsync(span.milliseconds);
          await drawn();
        });

      const nameOf = async (s: Rendered, key: string): Promise<string> =>
        (await nodesOf(s))[key].name;

      /** lengthen gives a part a longer name, and returns once the layout moves it. */
      const lengthen = async (
        s: Rendered,
        key: string,
        from: string,
      ): Promise<void> => {
        const move = moved(s, key);
        await rename(from, LONG);
        await move;
      };

      const settle = async (): Promise<void> => await pass(SETTLED);

      it("should take back the room for a longer name when an undo comes at once", async () => {
        const s = await render(named());
        await lengthen(s, "a", "A");
        s.undo();
        await settle();
        expect(await nameOf(s, "a")).toBe("A");
        expect(await placeOf(s)).toMatchObject({ a: first, b: second, g: AT });
      });

      it("should make the room again when a redo follows an undo at once", async () => {
        const s = await render([...named(), tile("d", { x: 500, y: 300 })]);
        const from = body("d");
        await drag(from, xy.translate(from, { x: 40, y: 0 }));
        await expect.poll(async () => (await placeOf(s)).d.x).toBeGreaterThan(520);
        // The drag ignores a click until the clock moves.
        await pass(APART);
        const { d } = await placeOf(s);
        await lengthen(s, "a", "A");
        const { a, b } = await placeOf(s);
        s.undo();
        await settle();
        s.undo();
        await expectPlaces(s, { a: first, b: second, d: { x: 500, y: 300 } });
        s.redo();
        await expectPlaces(s, { a: first, b: second, d });
        s.redo();
        await expectPlaces(s, { a, b, d, g: AT });
        expect(await nameOf(s, "a")).toBe(LONG);
        await settle();
        s.undo();
        await expectPlaces(s, { a: first, b: second });
        expect(await nameOf(s, "a")).toBe(LONG);
      });

      it("should make no room again when another edit follows the undo", async () => {
        const s = await render([...named(), tile("d", { x: 500, y: 300 })]);
        await lengthen(s, "a", "A");
        s.undo();
        const el = nodeEl("a");
        assert(el instanceof HTMLElement);
        // A live value makes the part taller.
        el.style.minHeight = "140px";
        await settle();
        const from = body("d");
        await drag(from, xy.translate(from, { x: 40, y: 0 }));
        await settle();
        expect(await placeOf(s)).toMatchObject({ a: first, b: second, g: AT });
      });

      it("should keep the room for one name when an undo takes back the next", async () => {
        const s = await render([
          group("g", AT, { layout: COLUMN }),
          { ...tile("a", first, "g"), name: "A" },
          { ...tile("b", { x: AT.x, y: second.y + NAMED }, "g"), name: "B" },
        ]);
        await lengthen(s, "a", "A");
        await pass(APART);
        const before = await placeOf(s);
        await lengthen(s, "b", "B");
        s.undo();
        await settle();
        expect(await nameOf(s, "a")).toBe(LONG);
        expect(await nameOf(s, "b")).toBe("B");
        expect(await placeOf(s)).toEqual(before);
        s.redo();
        await expect
          .poll(async () => (await placeOf(s)).b.y)
          .toBeGreaterThan(before.b.y);
        expect(await nameOf(s, "b")).toBe(LONG);
      });

      /** duplicates copies the selection many times, with a pause after each copy. */
      const duplicates = async (count: number, pause: TimeSpan): Promise<void> => {
        focusCanvas();
        for (let i = 0; i < count; i++) {
          await pressDuplicate();
          await pass(pause);
        }
      };

      const countOf = async (s: Rendered): Promise<number> =>
        (await s.stored()).nodes.length;

      /** partsAt returns the places of the parts of g, from left to right. */
      const partsAt = async (s: Rendered): Promise<xy.XY[]> =>
        (await s.stored()).nodes
          .filter((n) => n.parent === "g")
          .map((n) => n.position)
          .sort((a, b) => a.x - b.x);

      it("should undo two duplicates one at a time", async () => {
        const s = await render(row(), [], ["a"]);
        await duplicates(2, APART);
        await settle();
        expect(await partsAt(s)).toEqual(placesOf(5));
        s.undo();
        await expect.poll(async () => await countOf(s)).toBe(5);
        s.undo();
        await expect.poll(async () => await countOf(s)).toBe(4);
        const [a, b, c] = placesOf(3);
        await expectPlaces(s, { a, b, c });
      });

      it("should undo only some of the copies of a held duplicate key", async () => {
        const s = await render(row(), [], ["a"]);
        await duplicates(20, TimeSpan.milliseconds(40));
        await settle();
        expect(await partsAt(s)).toEqual(placesOf(23));
        s.undo();
        await settle();
        expect(await countOf(s)).toBeGreaterThan(8);
      });

      it("should undo a rename apart from the paste before it", async () => {
        const s = await render(
          [group("g", AT, { layout: ROW }), { ...tile("a", AT, "g"), name: "A" }],
          [],
          ["a", "g"],
        );
        focusCanvas();
        await copyAndPaste();
        await expect.poll(async () => await countOf(s)).toBe(4);
        await pass(APART);
        const copy = (await s.stored()).nodes.find(
          ({ key, config }) => config.variant === "tank" && key !== "a",
        );
        assert(copy != null);
        await client.schematics.dispatch(
          s.key,
          schematic.set({ path: ["nodes", copy.key, "name"], value: LONG }),
        );
        await settle();
        // The room for the name is a step of its own.
        await client.schematics.undo(s.key);
        await client.schematics.undo(s.key);
        expect(await countOf(s)).toBe(4);
        expect(await nameOf(s, copy.key)).toBe("A");
        await client.schematics.undo(s.key);
        expect(await countOf(s)).toBe(2);
      });

      it("should undo a field that a person steps through in few steps", async () => {
        const s = await render(row());
        const path = ["nodes", "a", "config", "dimensions", "width"];
        for (let i = 1; i <= 12; i++) {
          await client.schematics.dispatch(
            s.key,
            schematic.set({ path, value: 60 + i * 5 }),
          );
          await pass(TimeSpan.milliseconds(150));
        }
        await settle();
        const [first, second, third] = placesOf(3);
        const by = { x: 60, y: 0 };
        expect(await placeOf(s)).toMatchObject({
          a: first,
          b: xy.translate(second, by),
          c: xy.translate(third, by),
        });
        let steps = 0;
        while (await client.schematics.undo(s.key)) steps++;
        expect(steps).toBeLessThanOrEqual(4);
        expect(await placeOf(s)).toMatchObject({ a: first, b: second, c: third });
      });

      it("should undo a resize that pauses in one step", async () => {
        const s = await render(row());
        await enter("a");
        const from = center(
          query(
            '.react-flow__node[data-id="a"] .react-flow__resize-control.line.right',
          ),
        );
        const half = xy.translate(from, { x: 15, y: 0 });
        const to = xy.translate(from, { x: 30, y: 0 });
        await step("pointerdown", from, 1);
        await glide(from, half, 1);
        // Longer than the window that joins two edits.
        await pass(TimeSpan.milliseconds(600));
        await glide(half, to, 1);
        await step("pointerup", to, 0);
        await settle();
        const [first, second, third] = placesOf(3);
        expect((await placeOf(s)).b.x).toBeGreaterThan(second.x + 20);
        s.undo();
        await settle();
        expect(await placeOf(s)).toMatchObject({ a: first, b: second, c: third });
        expect(client.schematics.hasUndo(s.key)).toBe(false);
      });
    });

    it("should lay out the group again after an edit makes a part wider", async () => {
      const s = await renderSchematic(row());
      const [first, second, third] = placesOf(3);
      await enter("a");
      const grip = query(
        '.react-flow__node[data-id="a"] .react-flow__resize-control.line.right',
      );
      const from = center(grip);
      await drag(from, xy.translate(from, { x: 30, y: 0 }));
      const by = { x: 30, y: 0 };
      await expectPlaces(s, {
        a: first,
        b: xy.translate(second, by),
        c: xy.translate(third, by),
      });
    });

    it("should move no part when one grows with no edit, as a live value does", async () => {
      const s = await renderSchematic(row());
      const [a, b, c] = placesOf(3);
      const el = nodeEl("a");
      assert(el instanceof HTMLElement);
      await act(async () => {
        el.style.minWidth = "140px";
        await sleep.sleep(SETTLED);
      });
      // The frame holds what the part covers now, and b stays under it.
      expect(el.offsetWidth).toBe(140);
      expect(await placeOf(s)).toMatchObject({ a, b, c, g: AT });
    });

    it("should move no part after an edit from another client", async () => {
      const s = await renderSchematic(row());
      const [a, b, c] = placesOf(3);
      const path = ["nodes", "a", "config", "dimensions", "width"];
      const remote = createTestClient();
      await remote.schematics.retrieve(s.key);
      await remote.schematics.dispatch(s.key, schematic.set({ path, value: 120 }));
      await waitFor(() => expect(nodeEl("a").clientWidth).toBeGreaterThan(110));
      await act(async () => await sleep.sleep(SETTLED));
      expect(await placeOf(s)).toMatchObject({ a, b, c, g: AT });
    });
  });

  describe("look", () => {
    it("should draw the label above the padding, inside the frame", async () => {
      await renderSchematic([
        group("g", AT, {
          label: { text: "Supplies", align: "start" },
          padding: evenly(8),
        }),
        tile("a", xy.translate(AT, { x: 8, y: 8 }), "g"),
      ]);
      const label = await screen.findByText("Supplies");
      const text = label.closest(".pluto-group-box__label")!.getBoundingClientRect();
      const outline = query(".pluto-group-box__frame").getBoundingClientRect();
      const part = nodeEl("a").getBoundingClientRect();
      expect(text.top - outline.top).toBeCloseTo(8, 0);
      expect(text.left - outline.left).toBeCloseTo(8, 0);
      expect(part.top - text.bottom).toBeCloseTo(6, 0);
      expect(outline.right - part.right).toBeCloseTo(
        Math.max(8, 8 + text.width - part.width),
        0,
      );
      expect(outline.bottom - part.bottom).toBeCloseTo(8, 0);
    });

    /** fillsOf returns the colors that the canvas under the symbols fills with. */
    const fillsOf = (recorder: canvasTest.Recorder): unknown[] => {
      recorder.lower2d.calls.length = 0;
      recorder.renderLast(diagram.Diagram.TYPE);
      return recorder.lower2d.calls
        .filter((c) => c.op === "set:fillStyle")
        .map((c) => c.args[0]);
    };

    it("should draw the fill, the border, and the corners that a person sets", async () => {
      const recorder = canvasTest.record();
      await renderSchematic(
        [
          group("g", AT, {
            padding: evenly(20),
            fillColor: RED,
            strokeColor: { type: "fixed", value: color.construct("#00ff00") },
            borderRadius: 4,
          }),
          tile("a", xy.translate(AT, { x: 20, y: 20 }), "g"),
        ],
        [],
        [],
        { recorder },
      );
      const style = getComputedStyle(query(".pluto-group-box__frame"));
      expect(style.borderColor).toBe("rgb(0, 255, 0)");
      expect(style.borderRadius).toBe("4px");
      await waitFor(() => expect(fillsOf(recorder)).toContain("#ff0000"));
    });

    it("should draw no fill, no border, and no label unless a person sets them", async () => {
      const recorder = canvasTest.record();
      await renderSchematic(
        [
          group("g", AT, {
            label: { hidden: true },
            padding: evenly(20),
            layout: ROW,
          }),
          tile("a", xy.translate(AT, { x: 20, y: 20 }), "g"),
        ],
        [],
        [],
        { recorder },
      );
      const outline = await waitFor(() => query(".pluto-group-box__frame"));
      expect(getComputedStyle(outline).borderColor).toBe("rgba(0, 0, 0, 0)");
      expect(document.querySelector(".pluto-group-box__label")).toBeNull();
      expect(fillsOf(recorder)).toEqual([]);
    });

    it("should show only its frame after a box selects it", async () => {
      await renderSchematic(row());
      const outline = query(".pluto-group-box__frame").getBoundingClientRect();
      await boxDrag(
        { x: outline.right + 30, y: outline.bottom + 30 },
        { x: outline.left - 30, y: outline.top - 60 },
      );
      await waitFor(() => expect(selectedKeys()).toEqual(["a", "b", "c", "g"]));
      query(".pluto-group-box__frame.lyra--selected");
      const box = query(".react-flow__nodesselection-rect");
      expect(getComputedStyle(box).display).toBe("none");
    });

    describe("nested", () => {
      const framed = (key: string, by: number, parent?: string): NewNode =>
        group(
          key,
          xy.translate(AT, { x: by, y: by }),
          { fillColor: RED, padding: evenly(10) },
          parent,
        );

      const named = (side: "top" | "left", name: string): NewNode => ({
        key: "a",
        position: xy.translate(AT, { x: 20, y: 20 }),
        parent: "inner",
        name,
        config: {
          variant: "tank",
          dimensions: { width: 60, height: 40 },
          nozzles: NOZZLES,
          places: { items: [{ item: "label", side }] },
        },
      });

      it("should hold the frame of a group inside it, with the names there", async () => {
        await renderSchematic([
          framed("g", 0),
          framed("inner", 10, "g"),
          named("top", "A tank with a wide name"),
        ]);
        await waitFor(() => {
          const name = screen.getByText("A tank with a wide name");
          const { left, right } = name.getBoundingClientRect();
          expect(left).toBeLessThan(nodeEl("a").getBoundingClientRect().left - 5);
          const [outer, inner] = [frameOf("g"), frameOf("inner")];
          expect(left - inner.left).toBeCloseTo(10, 0);
          expect(inner.right - right).toBeCloseTo(10, 0);
          expect(inner.left - outer.left).toBeCloseTo(10, 0);
          expect(outer.right - inner.right).toBeCloseTo(10, 0);
          expect(inner.top - outer.top).toBeCloseTo(10, 0);
        });
      });

      it("should follow a name inside it that grows to the left", async () => {
        await renderSchematic([
          framed("g", 0),
          framed("inner", 10, "g"),
          named("left", "A"),
        ]);
        const before = await waitFor(() => {
          const outer = frameOf("g");
          expect(outer.left).toBeLessThan(
            nodeEl("a").getBoundingClientRect().left - 25,
          );
          return outer;
        });
        await rename("A", "A longer name");
        await waitFor(() => {
          expect(frameOf("inner").left).toBeLessThan(before.left);
          expect(frameOf("inner").left - frameOf("g").left).toBeCloseTo(10, 0);
        });
        expect(frameOf("g").right).toBeCloseTo(before.right, 0);
      });
    });

    it("should fit its frame with no border of its own at no padding", async () => {
      await renderSchematic([group("g", AT), tile("a", AT, "g")]);
      const outline = query(".pluto-group-box__frame").getBoundingClientRect();
      const part = nodeEl("a").getBoundingClientRect();
      expect([outline.x, outline.y, outline.width, outline.height]).toEqual([
        part.x,
        part.y,
        part.width,
        part.height,
      ]);
    });
  });

  describe("spacing bars", () => {
    const ALL = ["a", "b", "c", "g"];
    const HIT = ".pluto-spacing-bar__hit";

    it("should set the gap by a drag of a bar, as one undo step", async () => {
      const s = await renderSchematic(row(), [], ALL);
      await dragBar(bar("Gap"), { x: 14, y: 0 });
      await waitFor(async () => expect((await configOf(s)).layout?.gap).toBe(24));
      const [a, b, c] = placesOf(3, 24);
      await expectPlaces(s, { a, b, c });
      s.undo();
      await waitFor(async () => expect((await configOf(s)).layout?.gap).toBe(10));
      const [first, second, third] = placesOf(3);
      await expectPlaces(s, { a: first, b: second, c: third });
    });

    it("should share the drag of a later bar with the gaps before it", async () => {
      const s = await renderSchematic(row(), [], ALL);
      await dragBar(bar("Gap", 1), { x: 20, y: 0 });
      await waitFor(async () => expect((await configOf(s)).layout?.gap).toBe(20));
    });

    it("should type a gap after a click on a bar", async () => {
      const s = await renderSchematic(row(), [], ALL);
      await tap(center(bar("Gap")));
      const field = await screen.findByRole("textbox", { name: "Gap between columns" });
      fireEvent.change(field, { target: { value: "32" } });
      fireEvent.keyDown(field, { key: "Enter", code: "Enter" });
      await waitFor(async () => expect((await configOf(s)).layout?.gap).toBe(32));
      expect(screen.queryByRole("textbox", { name: "Gap between columns" })).toBeNull();
      expect(selectedKeys()).toEqual(ALL);
    });

    it.each([
      ["one side", {}, { ...evenly(20), right: 32 }],
      [
        "both sides across with Alt",
        { altKey: true },
        { ...evenly(20), right: 32, left: 32 },
      ],
      ["all four with Alt and Shift", { altKey: true, shiftKey: true }, evenly(32)],
      ["steps of 10 with Shift", { shiftKey: true }, { ...evenly(20), right: 30 }],
    ] as [string, Keys, schematic.Padding][])(
      "should set the padding of %s and keep the parts",
      async (_, keys, padding) => {
        const at = xy.translate(AT, { x: -20, y: -20 });
        const nodes = row({ padding: evenly(20) });
        nodes[0] = { ...nodes[0], position: at };
        const s = await renderSchematic(nodes, [], ALL);
        await dragBar(bar("Right padding"), { x: 12, y: 0 }, keys);
        await waitFor(async () => expect((await configOf(s)).padding).toEqual(padding));
        const [a, b, c] = placesOf(3);
        const g = { x: AT.x - padding.left, y: AT.y - padding.top };
        await expectPlaces(s, { a, b, c, g });
        s.undo();
        await waitFor(async () =>
          expect((await configOf(s)).padding).toEqual(evenly(20)),
        );
        await expectPlaces(s, { a, b, c, g: at });
      },
    );

    it("should leave the group as it was when Escape ends a drag", async () => {
      const s = await renderSchematic(row(), [], ALL);
      const from = center(bar("Left padding"));
      await step("pointerdown", from, 1);
      await glide(from, xy.translate(from, { x: -20, y: 0 }), 1);
      await waitFor(async () => expect((await configOf(s)).padding?.left).toBe(20));
      await act(async () => void fireEvent.keyDown(document.body, { key: "Escape" }));
      await waitFor(async () => expect((await configOf(s)).padding).toBeUndefined());
      expect(selectedKeys()).toEqual(ALL);
    });

    it("should keep its bars off the connection points at no padding and no gap", async () => {
      const width = 62;
      await renderSchematic(
        [
          group("g", AT, { layout: { ...ROW, gap: 0 } }),
          { ...valve("a", AT), parent: "g" },
          { ...valve("b", xy.translate(AT, { x: width, y: 0 })), parent: "g" },
        ],
        [],
        ["a", "b", "g"],
      );
      await waitFor(() => bar("Left padding"));
      const handles = document.querySelectorAll(".react-flow__handle");
      expect(handles.length).toBeGreaterThan(0);
      for (const handle of handles) {
        const { x, y } = center(handle);
        for (const el of document.querySelectorAll(HIT)) {
          const r = el.getBoundingClientRect();
          expect(x > r.left && x < r.right && y > r.top && y < r.bottom).toBe(false);
        }
      }
    });

    it("should show the padding bars only while the pointer is over the group", async () => {
      await renderSchematic(row(), [], ALL);
      const shown = (label: string): string =>
        getComputedStyle(bar(label), "::before").visibility;
      await userEvent.hover(document.body, { position: { x: 5, y: 5 } });
      expect(shown("Gap")).toBe("visible");
      expect(shown("Right padding")).toBe("hidden");
      await userEvent.hover(nodeEl("b"), { position: { x: 10, y: 30 } });
      await waitFor(() => expect(shown("Right padding")).toBe("visible"));
    });

    it("should show the padding bars alone for a free group", async () => {
      await renderSchematic(row({ layout: undefined }), [], ALL);
      expect(document.querySelectorAll(HIT)).toHaveLength(4);
    });

    it.each([
      ["a part", row(), ["a"]],
      [
        "a group and a loose part",
        [...row(), tile("d", { x: 400, y: 300 })],
        ["a", "b", "c", "d", "g"],
      ],
      ["a locked group", row().map((n) => ({ ...n, locked: true })), ALL],
      ["a container", [container("g", AT)], ["g"]],
      ["an assembly", row({ assembly: true, layout: undefined }), ALL],
    ] as [string, NewNode[], string[]][])(
      "should show no bars for %s",
      async (_, nodes, selected) => {
        await renderSchematic(nodes, [], selected);
        expect(selectedKeys()).toEqual(selected);
        expect(document.querySelector(HIT)).toBeNull();
      },
    );

    it("should show no bars while a person views the schematic", async () => {
      const s = await renderSchematic(row(), [], ALL);
      expect(document.querySelectorAll(HIT)).toHaveLength(6);
      await act(async () => s.edit());
      await waitFor(() => expect(document.querySelector(HIT)).toBeNull());
    });
  });
});
