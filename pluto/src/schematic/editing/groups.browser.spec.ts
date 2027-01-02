// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { color, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Schematic } from "@/schematic";
import {
  body,
  center,
  client,
  copyAndPaste,
  drag,
  focusCanvas,
  frame,
  glide,
  isOpened,
  junction,
  type NewNode,
  nodesOf,
  opened,
  pinchOut,
  pipe,
  pixels,
  pointsOf,
  port,
  pressDuplicate,
  query,
  type Rendered,
  renderSchematic,
  selectedKeys,
  step,
  tank,
  tap,
  valve,
  viewOf,
} from "@/schematic/editing/testutil";
import { srgb } from "@/schematic/testutil";

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("containers", () => {
    // A sealed container 300 by 200 with its top left at (300, 60).
    const CONTAINER: NewNode = {
      key: "c",
      position: { x: 300, y: 60 },
      zIndex: -1,
      config: {
        variant: "group_box",
        wall: {
          kind: "sealed",
          outline: { type: "builtin", name: "outline_can" },
          dimensions: { width: 300, height: 200 },
        },
      },
    };
    const parentOf = async (s: Rendered, key: string): Promise<string | undefined> =>
      (await s.stored()).nodes.find((n) => n.key === key)?.parent;

    it.each(["click", "drop"])(
      "should put a new assembly inside a container by %s, undo and redo it",
      async (method) => {
        const listed =
          method === "click" ? "heat_exchanger_jacketed" : "heat_exchanger_coil";
        const s = await renderSchematic([CONTAINER], [], [], { listed });
        if (method === "click") await s.add();
        else
          await s.haul(
            [
              Schematic.createHaulItem({
                key: "bath",
                config: { variant: "symbol", spec: { type: "builtin", name: listed } },
              }),
            ],
            center(query('.react-flow__node[data-id="c"]')),
          );
        const check = async () => {
          const { nodes } = await s.stored();
          expect(nodes).toHaveLength(4);
          const group = nodes.find((n) => n.parent === "c");
          expect(group?.config).toMatchObject({ variant: "group_box", assembly: true });
          const members = nodes.filter((n) => n.parent === group?.key);
          expect(members).toHaveLength(2);
          const tank = members.find(
            (n) => n.config.variant === "tank" && n.config.jacketCoverage == null,
          )!;
          const other = members.find((n) => n !== tank)!;
          if (method === "click") {
            expect(other.config).toMatchObject({ variant: "tank", jacketCoverage: 75 });
            expect(other.position.x).toBeCloseTo(tank.position.x - 16);
            expect(other.zIndex).toBeLessThan(tank.zIndex);
            expect(port(other.key, "7").x).toBeLessThan(port(other.key, "8").x);
            expect(
              document.querySelector(
                `.react-flow__handle[data-nodeid="${other.key}"][data-handleid="1"]`,
              ),
            ).toBeNull();
          } else
            expect(other.config).toMatchObject({
              variant: "symbol",
              spec: { name: "immersion_coil" },
            });
        };
        await waitFor(check);
        if (method === "click")
          await waitFor(() => expect(selectedKeys()).toHaveLength(3));
        s.undo();
        await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(1));
        s.redo();
        await waitFor(check);
      },
    );

    it("should copy a tank assembly with its own mount and move the copied parts together", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "agitator",
      });
      await s.add();
      const original = await nodesOf(s, 3);
      const hit = body("t");
      await tap(hit);
      await waitFor(() => expect(selectedKeys()).toHaveLength(4));
      focusCanvas();
      await pressDuplicate();
      const copied = (await nodesOf(s, 6)).filter(
        (n) => !original.some((o) => o.key === n.key),
      );
      const owner = copied.find((n) => n.config.variant === "group_box")!;
      expect(owner.config).toMatchObject({ assembly: true });
      const host = copied.find((n) => n.config.variant === "tank")!;
      const drive = copied.find((n) => n.config.variant === "symbol")!;
      expect([host.parent, drive.parent]).toEqual([owner.key, owner.key]);
      expect((await s.stored()).edges).toContainEqual(
        expect.objectContaining({
          source: expect.objectContaining({ node: drive.key }),
          target: expect.objectContaining({ node: host.key }),
        }),
      );
      const from = body(host.key);
      await drag(from, xy.translate(from, { x: 30, y: 10 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const by = (before: schematic.Node) =>
          xy.sub(nodes.find((n) => n.key === before.key)!.position, before.position);
        expect(by(host).x).toBeGreaterThan(0);
        expect(by(drive)).toEqual(by(host));
        expect(by(owner)).toEqual(by(host));
        expect(by(original[0])).toEqual(xy.ZERO);
      });
    });

    it("fits a replacement coil immediately and restores the old mount on undo", async () => {
      const s = await renderSchematic(
        [
          {
            key: "t",
            position: { x: 300, y: 100 },
            config: { variant: "tank", dimensions: { width: 250, height: 320 } },
          },
        ],
        [],
        [],
        { accessory: "agitator" },
      );
      await s.add();
      const nodes = await nodesOf(s, 3);
      const part = nodes.find((n) => n.config.variant === "symbol")!;
      fireEvent.dblClick(query(`.react-flow__node[data-id="${part.key}"]`));
      await waitFor(() => expect(selectedKeys()).toEqual([part.key]));
      const stored = async () =>
        (await s.stored()).nodes.find((n) => n.key === part.key);
      await s.change("immersion_coil");
      await waitFor(async () =>
        expect(await stored()).toMatchObject({
          position: { x: 300, y: 132 },
          config: { spec: { name: "immersion_coil" }, scale: 2 },
        }),
      );
      s.undo();
      await waitFor(async () => expect(await stored()).toEqual(part));
    });

    it("edits a fitted coil inside its tank without moving its ports", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "coil",
      });
      await s.add();
      const nodes = await nodesOf(s, 3);
      const coil = nodes.find((n) => n.config.variant === "symbol")!;
      const el = query(`.react-flow__node[data-id="${coil.key}"]`);
      fireEvent.dblClick(el);
      await waitFor(() => expect(selectedKeys()).toEqual([coil.key]));
      await step("pointermove", body(coil.key), 0);
      const from = await waitFor(() =>
        center(query(`[data-dimension-node="${coil.key}"][data-dimension="coilSpan"]`)),
      );
      const ports = () => [port(coil.key, "1"), port(coil.key, "2")];
      const before = ports();
      await glide(body(coil.key), from, 0);
      await drag(from, { x: from.x - 10, y: from.y });
      const stored = async () =>
        (await s.stored()).nodes.find((n) => n.key === coil.key)!;
      await waitFor(async () =>
        expect((await stored()).config).toMatchObject({
          ...coil.config,
          coilSpan: expect.any(Number),
        }),
      );
      expect(ports()).toEqual(before);
      expect(el.querySelector(".react-flow__resize-control.handle")).toBeNull();
      s.undo();
      await waitFor(async () => expect((await stored()).config).toEqual(coil.config));
      expect(ports()).toEqual(before);
    });

    it("should move a focused agitator alone and keep its mount through undo", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 200 })], [], [], {
        accessory: "agitator",
      });
      await s.add();
      const nodes = await nodesOf(s, 3);
      const host = nodes.find((n) => n.key === "t")!;
      const drive = nodes.find((n) => n.config.variant === "symbol")!;
      const { edges } = await s.stored();
      expect(edges).toHaveLength(1);
      fireEvent.dblClick(query(`.react-flow__node[data-id="${drive.key}"]`));
      await waitFor(() => expect(selectedKeys()).toEqual([drive.key]));
      const from = body(drive.key);
      await drag(from, xy.translate(from, { x: 0, y: -40 }));
      await waitFor(async () => {
        const next = await s.stored();
        const moved = next.nodes.find((n) => n.key === drive.key)!;
        expect(moved.position.y).toBeLessThan(drive.position.y);
        expect(moved.parent).toBe(drive.parent);
        expect(next.nodes.find((n) => n.key === "t")?.position).toEqual(host.position);
        expect(next.edges).toEqual(edges);
      });
      s.undo();
      await waitFor(async () => {
        const next = await s.stored();
        expect(next.nodes.find((n) => n.key === drive.key)).toEqual(drive);
        expect(next.edges).toEqual(edges);
      });
    });

    it("should select the assembly then the exposed jacket on a later click", async () => {
      const s = await renderSchematic([tank("t", { x: 300, y: 100 })], [], [], {
        accessory: "jacket",
      });
      await s.add();
      await waitFor(async () => expect((await s.stored()).nodes).toHaveLength(3));
      const { nodes } = await s.stored();
      const jacket = nodes.find(
        (n) => n.config.variant === "tank" && n.config.jacketCoverage != null,
      )!;
      const bounds = query(
        `.react-flow__node[data-id="${jacket.key}"]`,
      ).getBoundingClientRect();
      const exposed = {
        x: bounds.left + 0.05 * bounds.width,
        y: bounds.top + 0.15 * bounds.height,
      };
      await waitFor(() =>
        expect(
          document
            .elementFromPoint(exposed.x, exposed.y)
            ?.closest(".react-flow__node")
            ?.getAttribute("data-id"),
        ).toBe(jacket.key),
      );
      await tap(exposed);
      await waitFor(() =>
        expect(selectedKeys()).toEqual(nodes.map((n) => n.key).sort()),
      );
      await tap(exposed);
      await waitFor(() => expect(selectedKeys()).toEqual([jacket.key]));
    });

    it.each(["agitator", "coil", "jacket"] as const)(
      "should add a %s to a grouped tank in one assembly edit",
      async (accessory) => {
        const s = await renderSchematic(
          [CONTAINER, { ...tank("t", { x: 390, y: 70 }), parent: "c" }],
          [],
          [],
          { accessory },
        );
        await s.add();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(nodes).toHaveLength(4);
          const group = nodes.find((n) => n.parent === "c")!;
          expect(group.config).toMatchObject({ assembly: true });
          const part = nodes.find((n) => n.parent === group.key && n.key !== "t")!;
          expect(part).toBeDefined();
          if (accessory === "agitator") {
            expect(edges).toHaveLength(1);
            expect(
              Math.abs(port(part.key, "4").x - port("t", edges[0].target.param).x),
            ).toBeLessThan(1);
          }
          if (accessory === "jacket")
            expect(part.zIndex).toBeLessThan(nodes.find((n) => n.key === "t")!.zIndex);
        });
        s.undo();
        await waitFor(async () => {
          const { nodes, edges } = await s.stored();
          expect(nodes).toHaveLength(2);
          expect(nodes.find((n) => n.key === "t")?.parent).toBe("c");
          expect(edges).toHaveLength(0);
        });
      },
    );

    it("should put a symbol dropped inside a container in it, and undo both in one step", async () => {
      const s = await renderSchematic([CONTAINER, valve("v", { x: 100, y: 100 })]);
      const from = body("v");
      const into = center(query('.react-flow__node[data-id="c"]'));
      await drag(from, into);
      await waitFor(async () => expect(await parentOf(s, "v")).toBe("c"));
      s.undo();
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const v = nodes.find((n) => n.key === "v");
        expect(v?.parent).toBeUndefined();
        expect(v?.position).toEqual({ x: 100, y: 100 });
      });
    });

    it("should put a symbol dropped from the Symbols toolbar inside a container in it", async () => {
      const s = await renderSchematic([CONTAINER]);
      await s.haul(
        [
          Schematic.createHaulItem({
            key: "dropped",
            config: { variant: "symbol", spec: { type: "builtin", name: "valve" } },
          }),
        ],
        center(query('.react-flow__node[data-id="c"]')),
      );
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes).toHaveLength(2);
        expect(nodes.find((n) => n.key !== "c")?.parent).toBe("c");
      });
    });

    it("should write the size a container is resized to into its wall", async () => {
      const s = await renderSchematic([CONTAINER], [], ["c"]);
      const from = center(
        query(
          '.react-flow__node[data-id="c"] .react-flow__resize-control.bottom.right',
        ),
      );
      await drag(from, xy.translate(from, { x: 60, y: 40 }));
      await waitFor(async () => {
        const c = (await s.stored()).nodes.find((n) => n.key === "c");
        const wall = schematic.groupBoxNodeConfigZ.parse(c?.config).wall;
        expect(wall?.dimensions.width).toBeGreaterThan(330);
        expect(wall?.dimensions.height).toBeGreaterThan(220);
      });
    });

    it("should take a symbol dragged out of its container out of it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: -300, y: 0 }));
      await waitFor(async () => expect(await parentOf(s, "v")).toBeUndefined());
    });

    it("should keep in its container the copy that an Option-drag out leaves", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: -300, y: 0 }), { altKey: true });
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const copy = nodes.find((n) => !["c", "v"].includes(n.key));
        expect(copy).toMatchObject({ position: { x: 400, y: 140 }, parent: "c" });
        expect(nodes.find((n) => n.key === "v")?.parent).toBeUndefined();
      });
    });

    it("should keep a symbol dragged within its container in it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      fireEvent.dblClick(query('.react-flow__node[data-id="v"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["v"]));
      const from = body("v");
      await drag(from, xy.translate(from, { x: 60, y: 30 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.find((n) => n.key === "v")?.position.x).toBeGreaterThan(400);
      });
      expect(await parentOf(s, "v")).toBe("c");
      const { nodes } = await s.stored();
      expect(nodes.find((n) => n.key === "c")?.position).toEqual({ x: 300, y: 60 });
    });

    it("should move the symbols of a container with it", async () => {
      const s = await renderSchematic([
        CONTAINER,
        { ...valve("v", { x: 400, y: 140 }), parent: "c" },
      ]);
      const wall = query('.react-flow__node[data-id="c"]').getBoundingClientRect();
      const from = { x: wall.left + 20, y: wall.top + 40 };
      await drag(from, xy.translate(from, { x: 0, y: 120 }));
      await waitFor(async () => {
        const { nodes } = await s.stored();
        const c = nodes.find((n) => n.key === "c");
        const v = nodes.find((n) => n.key === "v");
        expect(c?.position.y).toBeGreaterThan(60);
        expect(v?.position.y).toBe(140 + ((c?.position.y ?? 60) - 60));
      });
      expect(await parentOf(s, "v")).toBe("c");
    });

    describe("wall crossings", () => {
      // The bottom wall of the can runs 0.75 above the bottom of its box, which sits 1
      // inside the node's border.
      const BOTTOM = 60 + 1 + 200 - 0.75;
      const LEAVING = [
        { ...valve("v", { x: 360, y: 140 }), parent: "c" },
        valve("w", { x: 360, y: 400 }),
      ];

      /** marksOf returns where each mark of a wall sits in the diagram: the point where
       * its line crosses the middle of the wall. */
      const marksOf = (): Array<{ mark: string; at: xy.XY }> =>
        Array.from(
          document.querySelectorAll<SVGGElement>(".pluto-lines__mark"),
          (g) => {
            const [, , , , x, y] =
              g
                .getAttribute("transform")
                ?.match(/-?[\d.]+/g)
                ?.map(Number) ?? [];
            return { mark: g.dataset.mark ?? "", at: { x, y } };
          },
        );

      it("should draw a port on the middle of the wall a pipe leaves", async () => {
        await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM, 1);
          expect(marks[0].at.x).toBeGreaterThan(300);
          expect(marks[0].at.x).toBeLessThan(600);
        });
      });

      it("should draw a feedthrough where a wire leaves a sealed wall", async () => {
        await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"], { variant: "electric" })],
        );
        await waitFor(() =>
          expect(marksOf().map((m) => m.mark)).toEqual(["feedthrough"]),
        );
      });

      it("should draw no mark where a pipe leaves a shield", async () => {
        const shield: NewNode = {
          ...CONTAINER,
          config: {
            variant: "group_box",
            wall: {
              kind: "shield",
              outline: { type: "builtin", name: "outline_box" },
              dimensions: { width: 300, height: 200 },
            },
          },
        };
        await renderSchematic(
          [shield, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => expect(pointsOf("e").length).toBeGreaterThan(1));
        expect(marksOf()).toEqual([]);
      });

      it("should draw a port on the drawn edge of a custom outline", async () => {
        // A rounded hull 240 by 160 in the middle of a drawing as big as the box.
        const markup =
          '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 200">' +
          '<ellipse cx="150" cy="100" rx="120" ry="80" fill="none" stroke="#888" ' +
          'stroke-width="2"/></svg>';
        const symbol = await client.schematics.symbols.create({
          name: `hull_${uuid.create()}`,
          data: schematic.symbol.specZ.parse({ drawing: { type: "svg", markup } }),
        });
        const hull: NewNode = {
          ...CONTAINER,
          config: {
            variant: "group_box",
            wall: {
              kind: "sealed",
              outline: { type: "custom", key: symbol.key },
              dimensions: { width: 300, height: 200 },
            },
          },
        };
        await renderSchematic([hull, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        // The box starts 1 inside the node's border, and the hull sits in its middle.
        const [x0, y0] = [301, 61];
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          const { x, y } = marks[0].at;
          const onHull = ((x - x0 - 150) / 120) ** 2 + ((y - y0 - 100) / 80) ** 2;
          expect(onHull).toBeCloseTo(1, 1);
          expect(Math.min(x - x0, x0 + 300 - x, y - y0, y0 + 200 - y)).toBeGreaterThan(
            15,
          );
        });
      });

      /** hullOf creates a custom outline of markup and returns a container of it. */
      const hullOf = async (markup: string): Promise<NewNode> => {
        const symbol = await client.schematics.symbols.create({
          name: `hull_${uuid.create()}`,
          data: schematic.symbol.specZ.parse({ drawing: { type: "svg", markup } }),
        });
        return withOutline({ type: "custom", key: symbol.key });
      };

      const withOutline = (outline: schematic.symbol.Ref): NewNode => ({
        ...CONTAINER,
        config: {
          variant: "group_box",
          wall: { kind: "sealed", outline, dimensions: { width: 300, height: 200 } },
        },
      });

      // A rounded hull 240 by 160 in the middle of a drawing as big as the box.
      const ELLIPSE =
        '<ellipse cx="150" cy="100" rx="120" ry="80" fill="none" stroke="#888" ' +
        'stroke-width="2"/>';
      const svgOf = (shapes: string): string =>
        `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 300 200">${shapes}</svg>`;

      it("should take no wall from an open shape of a custom outline", async () => {
        const open = await hullOf(
          svgOf('<path d="M30 20 V180 H270 V20" fill="none" stroke="#888"/>'),
        );
        await renderSchematic([open, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        await waitFor(() => {
          expect(pointsOf("e").length).toBeGreaterThan(1);
          expect(query('.react-flow__node[data-id="c"] path[d^="M30"]')).toBeDefined();
        });
        // The trace reports as the outline draws, and the lines lay out a frame later.
        await act(async () => {
          await frame();
          await frame();
        });
        expect(marksOf()).toEqual([]);
      });

      it("should take no wall from a shape of a custom outline that paints nothing", async () => {
        const hull = await hullOf(
          svgOf(`${ELLIPSE}<rect width="300" height="200" fill="none" stroke="none"/>`),
        );
        await renderSchematic([hull, ...LEAVING], [pipe("e", ["v", "2"], ["w", "1"])]);
        const [x0, y0] = [301, 61];
        await waitFor(() => {
          const marks = marksOf();
          expect(marks.map((m) => m.mark)).toEqual(["port"]);
          const { x, y } = marks[0].at;
          const onHull = ((x - x0 - 150) / 120) ** 2 + ((y - y0 - 100) / 80) ** 2;
          expect(onHull).toBeCloseTo(1, 1);
        });
      });

      it("should drop the trace of a custom outline once it changes or goes", async () => {
        const hull = await hullOf(svgOf(ELLIPSE));
        const s = await renderSchematic(
          [hull, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        // The hull's bottom sits 20 above the can's.
        await waitFor(() => expect(marksOf()[0]?.at.y).toBeLessThan(BOTTOM - 15));
        await client.schematics.dispatch(s.key, [
          schematic.set({
            path: ["nodes", "c", "config", "wall", "outline"],
            value: { type: "builtin", name: "outline_can" },
          }),
        ]);
        await waitFor(() => {
          const marks = marksOf();
          expect(marks).toHaveLength(1);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM, 1);
        });
        await client.schematics.dispatch(s.key, [schematic.removeNode({ key: "c" })]);
        await waitFor(() => expect(marksOf()).toEqual([]));
      });

      it("should move the mark of a wall with its container", async () => {
        const s = await renderSchematic(
          [CONTAINER, ...LEAVING],
          [pipe("e", ["v", "2"], ["w", "1"])],
        );
        await waitFor(() => expect(marksOf()).toHaveLength(1));
        const wall = query('.react-flow__node[data-id="c"]').getBoundingClientRect();
        const from = { x: wall.left + 20, y: wall.top + 40 };
        await drag(from, xy.translate(from, { x: 0, y: 80 }));
        let moved = 0;
        await waitFor(async () => {
          const { nodes } = await s.stored();
          moved = (nodes.find((n) => n.key === "c")?.position.y ?? 60) - 60;
          expect(moved).toBeGreaterThan(0);
        });
        await waitFor(() => {
          const marks = marksOf();
          expect(marks).toHaveLength(1);
          expect(marks[0].at.y).toBeCloseTo(BOTTOM + moved, 1);
        });
      });
    });
  });

  describe("groups", () => {
    const { PADDING } = Schematic.Node.GroupBox;
    // The group as the upgrade leaves one of 0.62.
    const GROUP: NewNode = {
      key: "g",
      position: { x: 80, y: 60 },
      config: {
        variant: "group_box",
        label: { hidden: true },
        padding: { top: 40, right: PADDING, bottom: PADDING, left: PADDING },
      },
    };
    const NODES: NewNode[] = [
      GROUP,
      { ...valve("a", { x: 100, y: 100 }), parent: "g" },
      { ...valve("b", { x: 300, y: 100 }), parent: "g" },
    ];
    const EDGES = [pipe("p", ["a", "2"], ["b", "1"])];

    const positions = async (s: Rendered): Promise<Record<string, xy.XY>> =>
      Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n.position]));

    const LOCKED_B = NODES.map((n) => (n.key === "b" ? { ...n, locked: true } : n));
    // A drag of member a moves a, b, and the group box g by the same offset.
    const expectGroupMovesOnDrag = async (s: Rendered): Promise<void> => {
      const from = body("a");
      await drag(from, xy.translate(from, { x: 60, y: 40 }));
      await waitFor(async () => {
        const at = await positions(s);
        const by = xy.sub(at.a, { x: 100, y: 100 });
        expect(by.x).toBeGreaterThan(0);
        expect(xy.sub(at.b, { x: 300, y: 100 })).toEqual(by);
        expect(xy.sub(at.g, { x: 80, y: 60 })).toEqual(by);
      });
    };

    const FOCUSED = CSS.BEM("schematic", "node", "focused");
    const focused = (key: string): boolean =>
      document.querySelector(`.react-flow__node[data-id="${key}"] > .${FOCUSED}`) !=
      null;

    it("should select a group and the lines it holds on a click of a member", async () => {
      await renderSchematic(NODES, EDGES);
      await tap(body("a"));
      expect(selectedKeys()).toEqual(["a", "b", "g", "p"]);
      // The group box is the one outline. The spec reads the ring by its offset, which
      // takes no theme token.
      const ring = (key: string): string =>
        getComputedStyle(query(`.react-flow__node[data-id="${key}"]`)).outlineOffset;
      expect(ring("g")).toBe("2px");
      expect(ring("a")).toBe("0px");
    });

    it("should select a pasted group with the line it holds", async () => {
      const s = await renderSchematic(NODES, EDGES, ["a", "b", "g", "p"]);
      focusCanvas();
      await copyAndPaste();
      let pasted: string[] = [];
      await waitFor(async () => {
        const { nodes, edges } = await s.stored();
        pasted = [...nodes, ...edges]
          .map(({ key }) => key)
          .filter((key) => !["a", "b", "g", "p"].includes(key))
          .sort();
        expect(pasted).toHaveLength(4);
      });
      await waitFor(() =>
        expect([...(s.onSelectionChange.mock.lastCall?.[0] ?? [])].sort()).toEqual(
          pasted,
        ),
      );
    });

    it("should move the whole group on a drag of a member", async () => {
      const s = await renderSchematic(NODES, EDGES);
      await expectGroupMovesOnDrag(s);
    });

    it("should move the whole group on a drag of a member selected without it", async () => {
      const s = await renderSchematic(NODES, EDGES, ["a"]);
      await expectGroupMovesOnDrag(s);
    });

    it("should keep a locked member out of its group on a delete of the group", async () => {
      const s = await renderSchematic(LOCKED_B, EDGES);
      fireEvent.contextMenu(query('.react-flow__node[data-id="a"]'));
      fireEvent.click(
        await screen.findByRole("menuitem", { name: /^Delete/, hidden: true }),
      );
      await waitFor(async () => {
        const { nodes } = await s.stored();
        expect(nodes.map((n) => n.key)).toEqual(["b"]);
        expect(nodes[0].parent).toBeUndefined();
      });
    });

    it("should move a locked member with its group on a drag of the group", async () => {
      const s = await renderSchematic(LOCKED_B, EDGES);
      await expectGroupMovesOnDrag(s);
    });

    it("should move a member alone after a double-click, and fit the box to it", async () => {
      const s = await renderSchematic(NODES, EDGES);
      fireEvent.dblClick(query('.react-flow__node[data-id="a"]'));
      await waitFor(() => expect(selectedKeys()).toEqual(["a"]));
      expect(focused("g")).toBe(true);
      const from = body("a");
      await drag(from, xy.translate(from, { x: -60, y: 0 }));
      await waitFor(async () => {
        const at = await positions(s);
        expect(at.a.x).toBeLessThan(100);
        expect(at.b).toEqual({ x: 300, y: 100 });
        expect(at.g).toEqual({ x: at.a.x - PADDING, y: 60 });
      });
    });

    it("should select the whole group and leave it on Escape", async () => {
      await renderSchematic(NODES, EDGES);
      fireEvent.dblClick(query('.react-flow__node[data-id="a"]'));
      await waitFor(() => expect(focused("g")).toBe(true));
      await act(async () => {
        fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
        fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
      });
      await waitFor(() => expect(selectedKeys()).toEqual(["a", "b", "g", "p"]));
      expect(focused("g")).toBe(false);
    });

    it("should take only the junction on a press of its tee", async () => {
      await renderSchematic(
        [
          GROUP,
          { ...valve("a", { x: 100, y: 100 }), parent: "g" },
          { ...junction("j", { x: 300, y: 118 }), parent: "g" },
          { ...valve("b", { x: 500, y: 100 }), parent: "g" },
        ],
        [pipe("aj", ["a", "2"], ["j", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      await tap(center(query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`)));
      expect(selectedKeys()).toEqual(["j"]);
    });

    it("should move only the junction on a drag of its tee", async () => {
      const s = await renderSchematic(
        [
          GROUP,
          { ...valve("a", { x: 100, y: 100 }), parent: "g" },
          { ...junction("j", { x: 300, y: 118 }), parent: "g" },
          { ...valve("b", { x: 500, y: 100 }), parent: "g" },
        ],
        [pipe("aj", ["a", "2"], ["j", "1"]), pipe("jb", ["j", "2"], ["b", "1"])],
      );
      const from = center(query(`.react-flow__node[data-id="j"] .${CSS.B("tee")}`));
      await drag(from, xy.translate(from, { x: 0, y: 60 }));
      await waitFor(async () => {
        const at = await positions(s);
        expect(at.j.y).toBeGreaterThan(118 - 16);
        expect(at.a).toEqual({ x: 100, y: 100 });
        expect(at.b).toEqual({ x: 500, y: 100 });
      });
    });
  });

  describe("order", () => {
    // zOf returns the level React Flow draws a symbol at.
    const zOf = (node: string): number =>
      Number(
        (query(`.react-flow__node[data-id="${node}"]`) as HTMLElement).style.zIndex,
      );

    const storedZ = async (s: Rendered): Promise<Record<string, number>> =>
      Object.fromEntries((await s.stored()).nodes.map((n) => [n.key, n.zIndex]));

    it("should draw a selected symbol under the lines and back over every symbol", async () => {
      const s = await renderSchematic(
        [valve("a", { x: 100, y: 100 }), valve("b", { x: 400, y: 100 })],
        [],
        ["a"],
      );
      await s.order("back");
      await waitFor(async () => expect((await storedZ(s)).a).toBeLessThanOrEqual(-2));
      // A selected symbol draws at its own level, not raised over the rest.
      await waitFor(async () => expect(zOf("a")).toEqual((await storedZ(s)).a));
      await s.order("front");
      await waitFor(async () => {
        const z = await storedZ(s);
        expect(z.a).toBeGreaterThan(z.b);
        expect(zOf("a")).toEqual(z.a);
      });
    });

    it("should step a symbol forward past only the symbol it overlaps", async () => {
      const s = await renderSchematic(
        [
          valve("a", { x: 100, y: 100 }),
          valve("b", { x: 110, y: 100 }),
          valve("c", { x: 600, y: 100 }),
        ],
        [],
        ["a"],
      );
      await s.order("forward");
      await waitFor(async () => {
        const z = await storedZ(s);
        expect(z.a).toBeGreaterThan(z.b);
        expect(z.a).toBeLessThan(z.c);
      });
    });
  });

  describe("layers", () => {
    const LAYER = window.CSS.supports("font: -apple-system-body")
      ? "transform"
      : "auto";
    // No engine but WebKit on a Mac has the layers, so each entry also holds whether
    // the schematic had opened.
    const OPENING = [
      [false, "auto"],
      [true, LAYER],
    ];

    const linesOf = (): Element | null => document.querySelector(`.${CSS.B("lines")}`);

    /**
     * opening returns the first and the last layer of the lines while run draws them,
     * up to when the schematic has opened.
     */
    const opening = async (run: () => unknown): Promise<unknown[]> => {
      const seen: [opened: boolean, layer: string][] = [];
      const watch = new MutationObserver(() => {
        const lines = linesOf();
        if (lines != null) seen.push([isOpened(), getComputedStyle(lines).willChange]);
      });
      watch.observe(document.body, {
        subtree: true,
        childList: true,
        attributeFilter: ["class"],
      });
      onTestFinished(() => watch.disconnect());
      await run();
      await opened();
      await frame();
      return [seen.at(0), seen.at(-1)];
    };

    const open = async (): Promise<Rendered> =>
      await renderSchematic([valve("a", { x: 100, y: 100 })]);

    const hide = async (s: Rendered): Promise<void> => {
      s.toggleVisible();
      await waitFor(() => expect(linesOf()).toBeNull());
    };

    it("should open with no layers, then give the lines one in WebKit alone", async () => {
      expect(await opening(open)).toEqual(OPENING);
    });

    it("should open again when its tab shows again", async () => {
      const s = await open();
      await hide(s);
      expect(await opening(() => s.toggleVisible())).toEqual(OPENING);
    });

    it("should open when its content gets a size after its tab shows", async () => {
      const s = await open();
      await hide(s);
      const content = document.querySelector<HTMLElement>(
        `.${CSS.BE("diagram", "container")}`,
      )!;
      content.style.display = "none";
      await frame();
      s.toggleVisible();
      // More frames than a schematic takes to open.
      for (let i = 0; i < 20; i++) await frame();
      expect(linesOf()).toBeNull();
      expect(await opening(() => (content.style.display = ""))).toEqual(OPENING);
    });

    // One layer makes WebKit draw the whole view at 100% and stretch it.
    it("should have no layer above 100%, so the symbols and lines stay sharp", async () => {
      const container: NewNode = {
        key: "c",
        position: { x: 300, y: 60 },
        zIndex: -1,
        config: {
          variant: "group_box",
          wall: {
            kind: "sealed",
            outline: { type: "builtin", name: "outline_can" },
            dimensions: { width: 300, height: 200 },
          },
        },
      };
      const select: NewNode = {
        key: "s",
        position: { x: 100, y: 300 },
        config: { variant: "select" },
      };
      await renderSchematic([valve("a", { x: 100, y: 100 }), container, select]);
      await opened();
      await tap(body("c"));
      await waitFor(() => expect(selectedKeys()).toEqual(["c"]));
      const layers = (): Element[] =>
        [...document.querySelectorAll(".react-flow__viewport *")].filter(
          (el) => getComputedStyle(el).willChange !== "auto",
        );
      const zoomTo = async (reached: (zoom: number) => boolean, deltaY: number) => {
        for (let i = 0; i < 20 && !reached(new DOMMatrix(viewOf()).a); i++)
          await pinchOut(body("a"), deltaY);
        expect(new DOMMatrix(viewOf()).a).toSatisfy(reached);
      };
      await zoomTo((zoom) => zoom < 1, 100);
      await waitFor(() => expect(getComputedStyle(linesOf()!).willChange).toBe(LAYER));
      await zoomTo((zoom) => zoom > 1, -100);
      await waitFor(() => expect(layers()).toEqual([]));
      await zoomTo((zoom) => zoom < 1, 100);
      await waitFor(() => expect(getComputedStyle(linesOf()!).willChange).toBe(LAYER));
    });

    /** fan is a red symbol with a part that turns, or none that moves. */
    const fan = async (turning: boolean): Promise<schematic.symbol.Ref> => {
      const { key } = await client.schematics.symbols.create({
        name: `fan_${uuid.create()}`,
        data: {
          drawing: {
            type: "svg",
            markup:
              '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><rect width="100" height="100" fill="#ff0000"/><rect class="fan" x="45" y="80" width="10" height="10"/></svg>',
          },
          parts: [{ key: "fan", name: "Fan", selectors: [".fan"] }],
          handles: [{ key: "1", position: { x: 0, y: 0.5 }, orientation: "left" }],
          states: [],
          commands: [],
          looks: turning
            ? [{ key: "spin", part: "fan", motion: { type: "spin", rate: 1 } }]
            : [],
          interactions: [],
          scale: 1,
          strokeScaled: false,
          previewViewport: { zoom: 1, position: { x: 0, y: 0 } },
        },
      });
      return { type: "custom", key };
    };

    // A pump draws in a frame, so its drawing is positioned.
    const pump = async (): Promise<schematic.symbol.Ref> => ({
      type: "builtin",
      name: "pump",
    });

    it.each<[string, () => Promise<schematic.symbol.Ref>, boolean]>([
      ["a drawing that stands still", async () => await fan(false), false],
      ["a drawing that moves", async () => await fan(true), false],
      ["a drawing that moves, in edit mode", async () => await fan(true), true],
      ["a drawing in a frame", pump, false],
      ["a drawing in a frame, in edit mode", pump, true],
    ])("should show a label on %s", async (_, createSpec, editable) => {
      const node: NewNode = {
        key: "f",
        name: "\u2588\u2588\u2588",
        position: { x: 100, y: 100 },
        config: {
          variant: "symbol",
          spec: await createSpec(),
          color: { type: "fixed", value: color.construct("#ff0000") },
          places: {
            items: [{ item: "label", side: "top", nudge: { x: 0, y: 50 } }],
            sides: [],
          },
        },
      };
      await renderSchematic([node], [], [], { editable });
      const label = query(`.${CSS.BE("symbol", "label")}`);
      const [shown] = await pixels([center(label)]);
      expect(shown).toEqual(srgb(getComputedStyle(label).color).slice(0, 3));
    });
  });
});
