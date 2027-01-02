// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, schematic } from "@synnaxlabs/client";
import { createRequestHold, createTestClient } from "@synnaxlabs/client/testutil";
import { box, type location, scale, uuid, xy } from "@synnaxlabs/x";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, beforeAll, describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import type { aether } from "@/aether/aether";
import { Schematic } from "@/schematic";
import {
  body,
  client,
  drag,
  frame,
  grab,
  type NewNode,
  query,
  type RenderOptions,
  renderSchematic,
  valve,
  zoomOut,
} from "@/schematic/editing/testutil";
import { createControl, type TestControl } from "@/telem/control/parts/testutil";
import { TelemTest } from "@/telem/testutil";
import { diagram } from "@/vis/diagram/aether";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";

const createChannel = async (): Promise<channel.Key> => {
  const { key } = await client.channels.create({
    name: `control_${uuid.create()}`,
    dataType: DataType.FLOAT32,
    virtual: true,
  });
  return key;
};

const pump = (
  key: string,
  position: xy.XY,
  command: channel.Key,
  config: Partial<schematic.SymbolNodeConfig> = {},
): NewNode => ({
  key,
  position,
  config: {
    variant: "symbol",
    spec: { type: "builtin", name: "pump" },
    states: [{ key: "active", source: { type: "channel", command } }],
    ...config,
  },
});

describe("Schematic editing", () => {
  beforeAll(async () => {
    // A menu here draws each item 75 px tall, so the page is tall enough for it.
    await page.viewport(1200, 1000);
  });

  describe("live values", () => {
    interface Drawn {
      texts: Record<string, xy.XY>;
      rects: box.Box[];
    }

    interface Live {
      pressure: (v: number) => void;
      level: (v: number) => void;
      /** Makes the changes, then returns what the canvas draws, in screen pixels. */
      drawn: (change: () => void) => Promise<Drawn>;
    }

    const renderLive = async (selected: string[] = []): Promise<Live> => {
      const recorder = canvasTest.record();
      const { factory, sources } = TelemTest.createChannels();
      const pressure = await createChannel();
      const level = await createChannel();
      await renderSchematic(
        [
          {
            key: "r",
            position: { x: 100, y: 100 },
            config: { variant: "readout", channel: pressure },
          },
          {
            key: "t",
            position: { x: 500, y: 100 },
            config: {
              variant: "tank",
              dimensions: { width: 120, height: 180 },
              channel: level,
            },
          },
        ],
        [],
        selected,
        { recorder, telemFactories: [factory] },
      );
      const set = (key: channel.Key, v: number): void => {
        const source = sources.get(key);
        assert(source != null, "nothing reads the channel");
        source.setValue(v);
      };
      return {
        pressure: (v) => set(pressure, v),
        level: (v) => set(level, v),
        drawn: async (change) => {
          recorder.renderLast(diagram.Diagram.TYPE);
          recorder.clear();
          await act(async () => {
            change();
            await frame();
            await frame();
          });
          recorder.renderLast(diagram.Diagram.TYPE);
          const texts: Drawn["texts"] = {};
          const rects: Drawn["rects"] = [];
          for (const { calls } of [recorder.upper2d, recorder.lower2d])
            for (const draw of canvasTest.replayTransforms(calls).draws) {
              const transform = new DOMMatrix(draw.transform);
              const at = (x: number, y: number): xy.XY =>
                xy.construct(new DOMPoint(x, y).matrixTransform(transform));
              if (draw.op === "fillText") {
                const [text, x, y] = draw.args as [string, number, number];
                texts[text] = at(x, y);
              } else if (draw.op === "rect") {
                const [x, y, width, height] = draw.args as number[];
                rects.push(box.construct(at(x, y), at(x + width, y + height)));
              }
            }
          return { texts, rects };
        },
      };
    };

    const boxOf = (node: string): box.Box =>
      box.construct(query(`.react-flow__node[data-id="${node}"]`));

    it.each<[string, string[], () => Promise<void>]>([
      ["after it opens", [], async () => {}],
      [
        "after a drag",
        [],
        async () => {
          await drag(body("r"), xy.translate(body("r"), { x: 60, y: 90 }));
          await drag(body("t"), xy.translate(body("t"), { x: -80, y: 40 }));
        },
      ],
      [
        "after a zoom",
        [],
        async () => {
          await zoomOut({ x: 400, y: 400 });
        },
      ],
      [
        "after a resize",
        ["t"],
        async () => {
          const corner = grab("t", "bottom.right");
          await drag(corner, xy.translate(corner, { x: 60, y: 80 }));
        },
      ],
    ])("should draw inside their symbols %s", async (_, selected, change) => {
      const live = await renderLive(selected);
      await change();
      const { texts, rects } = await live.drawn(() => {
        live.pressure(42);
        live.level(25);
      });
      expect(Object.keys(texts)).toEqual(["42.00"]);
      expect(box.contains(boxOf("r"), texts["42.00"])).toBe(true);
      const tank = boxOf("t");
      expect(rects.length).toBeGreaterThan(0);
      for (const rect of rects) expect(box.contains(tank, rect)).toBe(true);
      const level = rects[rects.length - 1];
      expect(box.height(level) / box.height(tank)).toBeCloseTo(0.25, 1);
      expect(box.bottom(tank) - box.bottom(level)).toBeLessThan(5);
    });

    it("should draw again only the symbol whose value changes", async () => {
      const live = await renderLive();
      await live.drawn(() => {
        live.pressure(42);
        live.level(25);
      });
      expect(await live.drawn(() => live.pressure(43))).toEqual({
        texts: { "43.00": expect.anything() },
        rects: [],
      });
      const { texts, rects } = await live.drawn(() => live.level(50));
      expect(texts).toEqual({});
      expect(rects.length).toBeGreaterThan(0);
    });
  });

  describe("places", () => {
    // Drags an item of a node straight down.
    const dropDown = async (
      node: string,
      item: string,
      by: number,
      ctrlKey: boolean = false,
    ): Promise<void> => {
      const el = await waitFor(() =>
        query(`.react-flow__node[data-id="${node}"] [data-grid-item="${item}"]`),
      );
      const { x, y } = box.center(box.construct(el));
      // Synthetic events have no pointer for the browser to capture.
      el.setPointerCapture = vi.fn();
      const at = { pointerId: 1, clientX: x, clientY: y + by, ctrlKey };
      fireEvent.pointerDown(el, { ...at, clientY: y, button: 0, isPrimary: true });
      fireEvent.pointerMove(el, at);
      await act(frame);
      fireEvent.pointerUp(el, at);
    };

    // Drags the name of a node past its symbol.
    const dropBelow = async (node: string, ctrlKey?: boolean): Promise<void> =>
      await dropDown(node, "label", 120, ctrlKey);

    const placesIn = (
      { nodes }: schematic.Schematic,
      key: string,
    ): schematic.Places | undefined => {
      const config = nodes.find((n) => n.key === key)?.config;
      if (config == null || !Schematic.Node.isLabeled(config)) return undefined;
      return config.places;
    };

    const NONE = { items: [], sides: [] };

    it("should move a name to another side, and back in one undo", async () => {
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          { ...valve("b", { x: 400, y: 100 }), name: "Outlet" },
        ],
        [],
        ["a"],
      );
      await dropBelow("a");
      await waitFor(async () =>
        expect(placesIn(await s.stored(), "a")?.items).toMatchObject([
          { item: "label", side: "bottom" },
        ]),
      );
      expect(placesIn(await s.stored(), "b")).toEqual(NONE);
      s.undo();
      await waitFor(async () => expect(placesIn(await s.stored(), "a")).toEqual(NONE));
    });

    it("should put the names of all selected symbols off their places alike", async () => {
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          { ...valve("b", { x: 400, y: 100 }), name: "Outlet" },
        ],
        [],
        ["a", "b"],
      );
      await dropBelow("a", true);
      const nudgeIn = async (key: string): Promise<xy.XY | undefined> =>
        placesIn(await s.stored(), key)?.items[0]?.nudge;
      await waitFor(async () => expect(await nudgeIn("b")).toBeDefined());
      const nudge = await nudgeIn("a");
      expect(nudge).not.toEqual(xy.ZERO);
      expect(await nudgeIn("b")).toEqual(nudge);
    });

    it("should move the name of each selected symbol that can move, in one undo", async () => {
      const left: schematic.Places = {
        items: [{ item: "control", side: "left", nudge: { x: -4, y: 2 } }],
        sides: [],
      };
      const turned = valve("b", { x: 300, y: 100 });
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          {
            ...turned,
            name: "Outlet",
            config: { ...turned.config, orientation: "top", places: left },
          } as NewNode,
          { ...valve("held", { x: 500, y: 100 }), name: "Held", locked: true },
          { ...valve("other", { x: 700, y: 100 }), name: "Other" },
        ],
        [],
        ["a", "b", "held"],
      );
      await dropBelow("a");
      await waitFor(async () => {
        const stored = await s.stored();
        expect(placesIn(stored, "a")?.items).toMatchObject([{ item: "label" }]);
        expect(placesIn(stored, "b")?.items).toHaveLength(2);
      });
      const stored = await s.stored();
      // The places of a turned body turn with it, and the name is below each on screen.
      for (const key of ["a", "b"]) {
        const name = box.construct(query(`[data-id="${key}"] .pluto-symbol__label`));
        expect(box.center(name).y).toBeGreaterThan(body(key).y);
      }
      expect(placesIn(stored, "b")?.items).toContainEqual(left.items[0]);
      expect(placesIn(stored, "held")).toEqual(NONE);
      expect(placesIn(stored, "other")).toEqual(NONE);
      s.undo();
      await waitFor(async () => {
        const before = await s.stored();
        expect(placesIn(before, "a")).toEqual(NONE);
        expect(placesIn(before, "b")).toEqual(left);
      });
    });

    it("should keep how another selected symbol lays out the side", async () => {
      const held: schematic.Places = {
        items: [{ item: "control", side: "bottom", nudge: xy.ZERO }],
        sides: [{ side: "bottom", direction: "x", align: "start" }],
      };
      const b = pump("b", { x: 400, y: 100 }, await createChannel(), { places: held });
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          { ...b, name: "Outlet" },
        ],
        [],
        ["a", "b"],
        { control: createControl() },
      );
      await dropBelow("a");
      await waitFor(async () =>
        expect(placesIn(await s.stored(), "b")?.items).toHaveLength(2),
      );
      expect(placesIn(await s.stored(), "b")?.sides).toEqual(held.sides);
    });

    it("should change no symbol when an item lands where it was", async () => {
      const left: schematic.Places = {
        items: [{ item: "label", side: "left", nudge: xy.ZERO }],
        sides: [],
      };
      const b = valve("b", { x: 400, y: 100 });
      const s = await renderSchematic(
        [
          { ...valve("a", { x: 100, y: 100 }), name: "Inlet" },
          { ...b, name: "Outlet", config: { ...b.config, places: left } } as NewNode,
        ],
        [],
        ["a", "b"],
      );
      await dropDown("a", "label", 8);
      // The next drop is the only edit, so one undo brings back the start.
      await dropBelow("a");
      await waitFor(async () =>
        expect(placesIn(await s.stored(), "b")?.items).toMatchObject([
          { item: "label", side: "bottom" },
        ]),
      );
      s.undo();
      await waitFor(async () => expect(placesIn(await s.stored(), "a")).toEqual(NONE));
      expect(placesIn(await s.stored(), "b")).toEqual(left);
    });

    describe("on a selected symbol that has nothing to move", () => {
      const BOX: NewNode = {
        key: "box",
        name: "Skid",
        position: { x: 300, y: 100 },
        config: { variant: "box", dimensions: { width: 200, height: 160 } },
      };

      const placedOn = (
        item: schematic.ItemKind,
        side: location.Location,
      ): schematic.Places => ({ items: [{ item, side, nudge: xy.ZERO }], sides: [] });

      const inlet = (places: schematic.Places): NewNode => {
        const node = valve("a", { x: 100, y: 100 });
        return {
          ...node,
          name: "Inlet",
          config: { ...node.config, places },
        } as NewNode;
      };

      it("should keep a name where it is when its body holds no name", async () => {
        // A name that its body cannot hold would go back to where it starts.
        const placed = placedOn("label", "left");
        const s = await renderSchematic([BOX, inlet(placed)], [], ["box", "a"]);
        await dropDown("box", "label", 90);
        await waitFor(async () =>
          expect(placesIn(await s.stored(), "box")?.items).toMatchObject([
            { item: "label", side: "center" },
          ]),
        );
        expect(placesIn(await s.stored(), "a")).toEqual(placed);
      });

      it("should store nothing for a symbol that has the item there already", async () => {
        const placed = placedOn("label", "bottom");
        const s = await renderSchematic([BOX, inlet(placed)], [], ["box", "a"]);
        await dropDown("a", "label", -120);
        await waitFor(async () =>
          expect(placesIn(await s.stored(), "a")?.items).toMatchObject([
            { item: "label", side: "top" },
          ]),
        );
        expect(placesIn(await s.stored(), "box")).toEqual(NONE);
      });

      it("should store nothing for a symbol with no such item", async () => {
        const a = pump("a", { x: 100, y: 100 }, await createChannel(), {
          places: placedOn("control", "top"),
        });
        const s = await renderSchematic([BOX, a], [], ["box", "a"], {
          control: createControl(),
        });
        await dropDown("a", "control", 120);
        await waitFor(async () =>
          expect(placesIn(await s.stored(), "a")?.items).toMatchObject([
            { item: "control", side: "bottom" },
          ]),
        );
        expect(placesIn(await s.stored(), "box")).toEqual(NONE);
      });
    });
  });

  // An icon that nobody placed shows its spot while a person operates the schematic.
  describe("control icon", () => {
    const boxIn = (node: string, selector: string): box.Box =>
      box.construct(query(`.react-flow__node[data-id="${node}"] ${selector}`));

    // The boxes of the symbols, then the lines, then the icons follow a change.
    const settle = async (): Promise<void> =>
      await act(async () => {
        for (let i = 0; i < 8; i++) await frame();
      });

    // The canvas of a spec draws no number, so this gives the box of a readout the
    // width that a longer number asks for.
    const widen = async (node: string, width: number): Promise<void> => {
      const el = query(
        `.react-flow__node[data-id="${node}"] .pluto-readout__reading`,
      ) as HTMLElement;
      el.style.minWidth = `${width}px`;
      await settle();
    };

    const FLOATING = ".pluto-symbol-control-icon--floating";

    it.each<["button" | "setpoint" | "select", string]>([
      ["button", ".pluto-symbol-strip"],
      ["setpoint", ".pluto-symbol-readout-tray"],
      ["select", ".pluto-symbol-readout-tray"],
    ])("should sit under what a %s reports", async (variant, lowest) => {
      const [command, state] = [await createChannel(), await createChannel()];
      const control = createControl();
      await renderSchematic(
        [
          {
            key: "a",
            position: { x: 300, y: 200 },
            config: { variant, commandChannel: command, stateChannel: state },
          },
        ],
        [],
        [],
        { control, editable: false },
      );
      await control.hold({ channel: command, key: "purge" });
      await waitFor(() => expect(query(FLOATING)).toBeTruthy());
      await settle();
      const icon = boxIn("a", FLOATING);
      const reported = boxIn("a", lowest);
      // The node draws a transparent border under the symbol, of up to 1 px.
      const gap = box.top(icon) - box.bottom(reported);
      expect(gap).toBeGreaterThanOrEqual(4);
      expect(gap).toBeLessThanOrEqual(5);
      expect(box.center(icon).x).toBeCloseTo(box.center(reported).x, 0);
    });

    describe("while a live value changes", () => {
      it("should place again only the icon of the symbol whose readout grew", async () => {
        const [rate, a, b] = [
          await createChannel(),
          await createChannel(),
          await createChannel(),
        ];
        const control = createControl();
        await renderSchematic(
          [
            {
              name: "Main pump",
              ...pump("a", { x: 300, y: 200 }, a, {
                states: [
                  { key: "rate", source: { type: "channel", key: rate } },
                  { key: "active", source: { type: "channel", command: a } },
                ],
                places: {
                  items: [
                    { item: "label", side: "bottom", nudge: xy.ZERO },
                    { item: "readout", side: "bottom", nudge: xy.ZERO },
                  ],
                  sides: [{ side: "bottom", direction: "x", align: "center" }],
                },
              }),
            },
            pump("b", { x: 400, y: 213 }, b),
          ],
          [],
          [],
          { control, editable: false },
        );
        await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
        await expect
          .poll(() => box.left(boxIn("a", FLOATING)))
          .toBeGreaterThan(box.right(boxIn("a", ".pluto-symbol__readout")));
        await settle();
        const still = boxIn("b", FLOATING);
        const before = boxIn("a", FLOATING);
        const label = boxIn("a", ".pluto-symbol__label");
        await widen("a", 240);
        expect(boxIn("a", ".pluto-symbol__label")).not.toEqual(label);
        const readout = boxIn("a", ".pluto-symbol__readout");
        expect(box.right(readout)).toBeGreaterThan(box.right(still));
        expect(boxIn("b", FLOATING)).toEqual(still);
        const after = boxIn("a", FLOATING);
        expect(after).not.toEqual(before);
        expect(box.areaIsZero(box.intersection(after, readout))).toBe(true);
        expect(box.areaIsZero(box.intersection(after, still))).toBe(true);
      });

      // The readout symbol r is beside the icon of a.
      const setupBeside = async ({
        editable = false,
        selected = [] as string[],
      } = {}): Promise<{
        key: string;
        readout: () => box.Box;
      }> => {
        const [rate, command] = [await createChannel(), await createChannel()];
        const control = createControl();
        const { key } = await renderSchematic(
          [
            pump("a", { x: 400, y: 355 }, command),
            {
              key: "r",
              position: { x: 340, y: 405 },
              config: { variant: "readout", channel: rate },
            },
          ],
          [],
          selected,
          { control, editable },
        );
        await control.hold({ channel: command, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        const readout = (): box.Box =>
          box.construct(query('.react-flow__node[data-id="r"]'));
        return { key, readout };
      };

      it("should hold an icon still when a readout symbol beside it grows", async () => {
        const { readout } = await setupBeside();
        const still = boxIn("a", FLOATING);
        await widen("r", 110);
        expect(box.areaIsZero(box.intersection(readout(), still))).toBe(false);
        expect(boxIn("a", FLOATING)).toEqual(still);
      });

      it("should hold the icon of a selected symbol still while a person edits", async () => {
        const { readout } = await setupBeside({ editable: true, selected: ["a"] });
        const still = boxIn("a", FLOATING);
        await widen("r", 110);
        expect(box.areaIsZero(box.intersection(readout(), still))).toBe(false);
        expect(boxIn("a", FLOATING)).toEqual(still);
      });

      it("should move an icon out of the way of a symbol that a person widens", async () => {
        const { key, readout } = await setupBeside();
        const before = boxIn("a", FLOATING);
        await act(async () => {
          await client.schematics.dispatch(
            key,
            schematic.set({ path: ["nodes", "r", "config", "inlineSize"], value: 110 }),
          );
        });
        await waitFor(() =>
          expect(box.areaIsZero(box.intersection(readout(), before))).toBe(false),
        );
        await settle();
        expect(box.areaIsZero(box.intersection(readout(), boxIn("a", FLOATING)))).toBe(
          true,
        );
      });
    });

    describe("beside a readout that takes its size late", () => {
      interface Late {
        /** node is a symbol at (300, 200) whose readout takes its size on release. */
        node: NewNode;
        options: RenderOptions;
        release: () => void;
      }

      const lateNames = async (
        node: (state: channel.Key, enumeration: string) => NewNode["config"],
      ): Promise<Late> => {
        const { key } = await client.enumerations.create({
          name: uuid.create(),
          entries: [
            {
              key: uuid.create(),
              name: "Closed and locked by the interlock",
              value: 0,
            },
            { key: uuid.create(), name: "Open", value: 1 },
          ],
        });
        const { middleware, engage, release } = createRequestHold((target) =>
          target.endsWith("/enumeration/retrieve"),
        );
        engage();
        return {
          node: {
            key: "r",
            position: { x: 300, y: 200 },
            config: node(await createChannel(), key),
          },
          options: { viewer: createTestClient({ middleware: [middleware] }) },
          release,
        };
      };

      // The canvas of a spec draws nothing, so release draws each number once.
      const lateNumber = async (
        node: (rate: channel.Key) => NewNode["config"],
      ): Promise<Late> => {
        const draws = new Map<string, () => void>();
        class LateReadout extends readout.Numeric {
          override afterUpdate(ctx: aether.Context): void {
            super.afterUpdate(ctx);
            draws.set(this.key, () =>
              this.afterDraw(
                this.layout({
                  region: box.ZERO,
                  canvases: ["upper2d"],
                  pointer: null,
                  viewportScale: scale.XY.IDENTITY,
                }),
              ),
            );
          }
        }
        return {
          node: {
            key: "r",
            position: { x: 300, y: 200 },
            config: node(await createChannel()),
          },
          options: { registry: { [readout.Numeric.TYPE]: LateReadout } },
          release: () => {
            for (const draw of draws.values()) draw();
          },
        };
      };

      it.each<[string, () => Promise<Late>, string, xy.XY]>([
        [
          "the names of a state",
          async () =>
            await lateNames((state, enumeration) => ({
              variant: "symbol",
              spec: { type: "builtin", name: "valve" },
              states: [
                { key: "active", enumeration, source: { type: "channel", key: state } },
              ],
            })),
          ".pluto-symbol__readout",
          { x: 420, y: 213 },
        ],
        [
          "the names of a readout symbol",
          async () =>
            await lateNames((channel, enumeration) => ({
              variant: "readout",
              channel,
              enumeration,
            })),
          ".pluto-readout",
          { x: 420, y: 150 },
        ],
        [
          "the default width of a number",
          async () =>
            await lateNumber((rate) => ({
              variant: "symbol",
              spec: { type: "builtin", name: "pump" },
              states: [
                {
                  key: "rate",
                  source: { type: "channel", key: rate },
                  precision: 10,
                },
              ],
            })),
          ".pluto-symbol__readout",
          { x: 365, y: 213 },
        ],
        [
          "the default width of a readout symbol",
          async () =>
            await lateNumber((channel) => ({
              variant: "readout",
              channel,
              precision: 10,
            })),
          ".pluto-readout",
          { x: 380, y: 150 },
        ],
      ])("should move an icon out of the way of %s", async (_, late, readout, at) => {
        const { node, options, release } = await late();
        const command = await createChannel();
        const control = createControl();
        await renderSchematic([node, pump("b", at, command)], [], [], {
          ...options,
          control,
          editable: false,
        });
        await control.hold({ channel: command, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        const before = boxIn("b", FLOATING);
        const small = boxIn("r", readout);
        await act(async () => release());
        await waitFor(() =>
          expect(box.width(boxIn("r", readout))).toBeGreaterThan(box.width(small)),
        );
        await settle();
        const wide = boxIn("r", readout);
        expect(box.areaIsZero(box.intersection(wide, before))).toBe(false);
        expect(box.areaIsZero(box.intersection(wide, boxIn("b", FLOATING)))).toBe(true);
      });
    });

    describe("beside an icon that a person placed", () => {
      // The clear spot beside the readout of a is also the spot below b.
      const setup = async (
        order: ["a", "b"] | ["b", "a"],
        side: location.Outer,
      ): Promise<{ control: TestControl; a: channel.Key }> => {
        const [rate, a, b] = [
          await createChannel(),
          await createChannel(),
          await createChannel(),
        ];
        const control = createControl();
        const nodes = {
          a: pump("a", { x: 300, y: 200 }, a, {
            states: [
              { key: "rate", source: { type: "channel", key: rate } },
              { key: "active", source: { type: "channel", command: a } },
            ],
          }),
          b: pump("b", { x: 368, y: 214 }, b, {
            places: { items: [{ item: "control", side, nudge: xy.ZERO }], sides: [] },
          }),
        };
        await renderSchematic(
          order.map((key) => nodes[key]),
          [],
          [],
          { control, editable: false },
        );
        await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
        await waitFor(() => expect(query(FLOATING)).toBeTruthy());
        await settle();
        return { control, a };
      };

      it("should take the spot that the placed icon left free", async () => {
        await setup(["b", "a"], "top");
        expect(box.left(boxIn("a", FLOATING))).toBeGreaterThan(
          box.right(boxIn("a", ".pluto-symbol__readout")),
        );
      });

      it("should keep clear of the placed icon", async () => {
        const { control, a } = await setup(["a", "b"], "bottom");
        const placed = boxIn("b", ".pluto-control-icon");
        const icon = boxIn("a", FLOATING);
        expect(box.areaIsZero(box.intersection(icon, placed))).toBe(true);
        // The place of an icon stays when nobody has control of its symbol.
        await control.hold({ channel: a, key: "purge" });
        await waitFor(() =>
          expect(
            document.querySelector('[data-id="b"] .pluto-control-icon'),
          ).toBeNull(),
        );
        await settle();
        expect(boxIn("a", FLOATING)).toEqual(icon);
      });
    });

    /**
     * Renders a held pump a and a setpoint b whose hidden icon draws over the clear
     * spot below a. Resolves once the icon of a floats, with the box it floats in.
     */
    const renderHiddenIcon = async (x: number = 276) => {
      const [a, b] = [await createChannel(), await createChannel()];
      const control = createControl();
      const { key } = await renderSchematic(
        [
          pump("a", { x: 300, y: 200 }, a),
          {
            key: "b",
            position: { x, y: 297 },
            config: {
              variant: "setpoint",
              commandChannel: b,
              label: { hidden: true },
              control: { hidden: true },
              places: {
                items: [{ item: "control", side: "top", nudge: xy.ZERO }],
                sides: [],
              },
            },
          },
        ],
        [],
        [],
        { control, editable: false },
      );
      await control.hold({ channel: a, key: "purge" }, { channel: b, key: "purge" });
      await waitFor(() => expect(query(FLOATING)).toBeTruthy());
      await settle();
      const before = boxIn("a", FLOATING);
      return { key, before };
    };

    it("should keep clear of a placed icon that a person shows again", async () => {
      const { key, before } = await renderHiddenIcon();
      await act(async () => {
        await client.schematics.dispatch(
          key,
          schematic.set({
            path: ["nodes", "b", "config", "control"],
            value: { hidden: false },
          }),
        );
      });
      const shown = await waitFor(() => boxIn("b", ".pluto-control-icon"));
      await settle();
      expect(box.areaIsZero(box.intersection(shown, before))).toBe(false);
      expect(box.areaIsZero(box.intersection(shown, boxIn("a", FLOATING)))).toBe(true);
    });

    it("should hold still when the hidden icon of another symbol shows", async () => {
      // The Set button widens b to the right, which moves the icon at its center.
      const { before } = await renderHiddenIcon(262);
      const input = query('.react-flow__node[data-id="b"] input');
      await act(async () => {
        fireEvent.input(input, { target: { value: "42" } });
        fireEvent.blur(input);
      });
      await act(async () => void fireEvent.click(screen.getByText("Set")));
      const shown = await waitFor(() => boxIn("b", ".pluto-control-icon"));
      await settle();
      expect(box.areaIsZero(box.intersection(shown, before))).toBe(false);
      expect(boxIn("a", FLOATING)).toEqual(before);
    });

    it("should keep clear of a symbol that comes to its spot", async () => {
      const command = await client.channels.create({
        name: `command_${uuid.create()}`,
        dataType: DataType.UINT8,
        virtual: true,
      });
      const control = createControl();
      const { key } = await renderSchematic(
        [
          {
            key: "a",
            position: { x: 300, y: 200 },
            config: { variant: "setpoint", commandChannel: command.key },
          },
          { key: "b", position: { x: 600, y: 400 }, config: { variant: "setpoint" } },
        ],
        [],
        [],
        { control, editable: false },
      );
      await control.hold({ channel: command.key, key: "purge" });
      const boxOf = (selector: string): box.Box => box.construct(query(selector));
      const icon = (): box.Box => boxOf(".pluto-symbol-control-icon--floating");
      const a = boxOf('.react-flow__node[data-id="a"]');
      const under = await waitFor(icon);
      expect(box.top(under)).toBeGreaterThan(box.bottom(a));
      await act(async () => {
        await client.schematics.dispatch(
          key,
          schematic.setNodePosition({ key: "b", position: { x: 300, y: 250 } }),
        );
      });
      await waitFor(() => {
        expect(xy.equals(box.topLeft(icon()), box.topLeft(under))).toBe(false);
        const b = boxOf('.react-flow__node[data-id="b"]');
        expect(box.area(box.intersection(icon(), b))).toBe(0);
        expect(box.area(box.intersection(icon(), a))).toBe(0);
      });
    });
  });
});
