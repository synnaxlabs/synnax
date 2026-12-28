// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { location, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { Places } from "@/schematic/node/common/places";

const placesOf = (input: z.input<typeof schematic.placesZ>): schematic.Places =>
  schematic.placesZ.parse(input);

const EMPTY = placesOf({});

const FRAMES: Places.Frame[] = location.OUTER_LOCATIONS.flatMap((orientation) =>
  [false, true].map((mirrored) => ({ orientation, mirrored })),
);

const LABEL: Places.Placeable = { itemKey: "label", location: "top" };
const READOUT: Places.Placeable = { itemKey: "readout", location: "bottom" };
const CONTROL: Places.Placeable = { itemKey: "control", location: "bottom" };
const DELETED: Places.Placeable = {
  itemKey: "deleted",
  location: "bottom",
  fixed: true,
};
const ITEMS = [LABEL, READOUT, CONTROL, DELETED];

const keysOn = (sides: Places.Sides, side: location.Location): string[] =>
  sides[side].items.map(({ item }) => item.itemKey);

const arrange = (
  input: z.input<typeof schematic.placesZ>,
  frame: Places.Frame = Places.UPRIGHT,
  allowCenter: boolean = false,
): Places.Sides => Places.arrange(ITEMS, placesOf(input), frame, allowCenter);

/** Where a symbol in the frame draws a label that it stores on a side. */
const drawnSide = (side: location.Location, frame: Places.Frame): location.Location => {
  const places = placesOf({ items: [{ item: "label", side }] });
  return Places.sideOf({ variant: "symbol", places, ...frame }, "label", "top", true);
};

describe("Places", () => {
  describe("frameOf", () => {
    it("should turn with a symbol", () => {
      const frame = { orientation: "top", mirrored: true } as const;
      expect(Places.frameOf({ variant: "symbol", places: EMPTY, ...frame })).toEqual(
        frame,
      );
    });

    it("should stay upright for a body that stays still", () => {
      expect(
        Places.frameOf({ variant: "tank", places: EMPTY, orientation: "top" }),
      ).toEqual(Places.UPRIGHT);
    });
  });

  describe("sideOf", () => {
    it.each<[location.Outer, boolean, location.Outer[]]>([
      ["left", false, ["top", "right", "bottom", "left"]],
      ["top", false, ["left", "top", "right", "bottom"]],
      ["right", false, ["bottom", "left", "top", "right"]],
      ["bottom", false, ["right", "bottom", "left", "top"]],
      ["left", true, ["top", "left", "bottom", "right"]],
      ["top", true, ["left", "bottom", "right", "top"]],
    ])("should turn the sides of a body at %s, mirrored %s", (orientation, m, want) => {
      const frame = { orientation, mirrored: m };
      const sides = (["top", "right", "bottom", "left"] as const).map((s) =>
        drawnSide(s, frame),
      );
      expect(sides).toEqual(want);
    });

    it("should keep the center", () => {
      for (const frame of FRAMES) expect(drawnSide("center", frame)).toBe("center");
    });
  });

  describe("isLabelInside", () => {
    it.each<[location.Location | undefined, location.Location, boolean, boolean]>([
      [undefined, "top", true, false],
      [undefined, "center", false, true],
      ["center", "top", true, true],
      ["center", "top", false, false],
      ["center", "center", false, true],
      ["left", "center", true, false],
    ])("should place %s from %s, center allowed %s: %s", (side, start, allow, want) => {
      const items = side == null ? [] : [{ item: "label" as const, side }];
      expect(Places.isLabelInside(placesOf({ items }), start, allow)).toBe(want);
    });
  });

  describe("arrange", () => {
    it("should put each item on its own side, a fixed one last", () => {
      const sides = arrange({});
      expect(keysOn(sides, "top")).toEqual(["label"]);
      expect(keysOn(sides, "bottom")).toEqual(["readout", "control", "deleted"]);
      expect(sides.bottom).toMatchObject({ direction: "y", align: "center" });
      expect(sides.left).toMatchObject({ direction: "x", align: "center", items: [] });
    });

    it("should keep a floating item off the sides until the places list it", () => {
      const items = [LABEL, READOUT, { ...CONTROL, floating: true }];
      const free = Places.arrange(items, EMPTY, Places.UPRIGHT, false);
      expect(keysOn(free, "bottom")).toEqual(["readout"]);
      expect(Places.holds(free, "readout")).toBe(true);
      expect(Places.holds(free, "control")).toBe(false);
      const places = placesOf({ items: [{ item: "control", side: "left" }] });
      const placed = Places.arrange(items, places, Places.UPRIGHT, false);
      expect(keysOn(placed, "left")).toEqual(["control"]);
      expect(Places.holds(placed, "control")).toBe(true);
    });

    it("should follow the order of the places", () => {
      const items = [
        { item: "control", side: "bottom" },
        { item: "label", side: "bottom" },
        { item: "readout", side: "bottom" },
      ] as const;
      expect(keysOn(arrange({ items: [...items] }), "bottom")).toEqual([
        "control",
        "label",
        "readout",
        "deleted",
      ]);
    });

    it("should put an item with no place before the listed one that it comes before", () => {
      const sides = arrange({ items: [{ item: "control", side: "bottom" }] });
      expect(keysOn(sides, "bottom")).toEqual(["readout", "control", "deleted"]);
    });

    it("should put an item with no place after a listed one that comes before it", () => {
      const sides = arrange({ items: [{ item: "label", side: "bottom" }] });
      expect(keysOn(sides, "bottom")).toEqual([
        "label",
        "readout",
        "control",
        "deleted",
      ]);
    });

    it("should hold a label inside a body that allows it, and no other item", () => {
      const items = [
        { item: "label", side: "center" },
        { item: "readout", side: "center" },
      ] as const;
      const sides = arrange({ items: [...items] }, Places.UPRIGHT, true);
      expect(keysOn(sides, "center")).toEqual(["label"]);
      expect(keysOn(sides, "bottom")).toEqual(["readout", "control", "deleted"]);
    });

    it("should put a label inside a body that cannot hold it on its own side", () => {
      const sides = arrange({ items: [{ item: "label", side: "center" }] });
      expect(keysOn(sides, "center")).toEqual([]);
      expect(keysOn(sides, "top")).toEqual(["label"]);
    });

    it("should turn a stored side, and keep the side of an item with no place", () => {
      const sides = arrange(
        { items: [{ item: "readout", side: "right" }] },
        { orientation: "top", mirrored: false },
      );
      expect(keysOn(sides, "top")).toEqual(["label", "readout"]);
    });

    it("should keep the direction of a side that turns", () => {
      const sides = arrange(
        { sides: [{ side: "bottom", direction: "x" }] },
        { orientation: "top", mirrored: false },
      );
      expect(sides.right.direction).toBe("x");
      expect(sides.bottom.direction).toBe("y");
    });

    // The start of a side is its left or top end on the screen, so an end that a turn
    // puts on the other end swaps.
    it.each<[location.Outer, boolean, location.Outer, schematic.SideAlign]>([
      ["left", false, "bottom", "end"],
      ["left", true, "bottom", "start"],
      ["top", false, "right", "start"],
      ["top", true, "right", "end"],
      ["right", false, "top", "start"],
      ["bottom", false, "left", "end"],
    ])(
      "should keep the end of a bottom side with the body at %s, mirrored %s",
      (orientation, mirrored, side, align) => {
        const sides = arrange(
          { sides: [{ side: "bottom", direction: "y", align: "end" }] },
          { orientation, mirrored },
        );
        expect(sides[side].align).toBe(align);
      },
    );

    it("should turn a nudge with its side", () => {
      // A nudge out of the right side of the body points out of the side that it
      // turns to.
      const out: Record<location.Outer, xy.XY> = {
        left: { x: -10, y: 0 },
        right: { x: 10, y: 0 },
        top: { x: 0, y: -10 },
        bottom: { x: 0, y: 10 },
      };
      for (const stored of location.OUTER_LOCATIONS)
        for (const frame of FRAMES) {
          const items = [{ item: "label" as const, side: stored, nudge: out[stored] }];
          const side = drawnSide(stored, frame) as location.Outer;
          const { nudge } = arrange({ items }, frame)[side].items.find(
            ({ item }) => item === LABEL,
          )!;
          expect(nudge.x).toBeCloseTo(out[side].x);
          expect(nudge.y).toBeCloseTo(out[side].y);
        }
    });
  });

  describe("isLaidOut", () => {
    it("should be false until a side takes another direction or alignment", () => {
      expect(Object.values(arrange({})).some(Places.isLaidOut)).toBe(false);
    });

    it.each([
      ["direction", { side: "top", direction: "x" }],
      ["alignment", { side: "top", direction: "y", align: "start" }],
    ] as const)("should be true for a side with another %s", (_, side) => {
      expect(Places.isLaidOut(arrange({ sides: [side] }).top)).toBe(true);
    });
  });

  describe("layoutKey", () => {
    it.each<[string, z.input<typeof schematic.placesZ>]>([
      ["side", { items: [{ item: "label", side: "left" }] }],
      [
        "order",
        {
          items: [
            { item: "control", side: "bottom" },
            { item: "readout", side: "bottom" },
          ],
        },
      ],
      ["direction", { sides: [{ side: "bottom", direction: "x" }] }],
      ["alignment", { sides: [{ side: "bottom", direction: "y", align: "end" }] }],
      ["nudge", { items: [{ item: "label", side: "top", nudge: { x: 1, y: 0 } }] }],
    ])("should change with the %s of an item", (_, input) => {
      const key = Places.layoutKey(arrange(input));
      expect(key).not.toBe(Places.layoutKey(arrange({})));
    });

    it("should not change with an empty side", () => {
      const sides = arrange({ sides: [{ side: "left", direction: "y" }] });
      expect(Places.layoutKey(sides)).toBe(Places.layoutKey(arrange({})));
    });
  });

  describe("move and sideOf", () => {
    it("should put the item on the side of the screen it moved to", () => {
      for (const frame of FRAMES)
        for (const side of [...location.OUTER_LOCATIONS, "center"] as const) {
          const places = Places.move(EMPTY, frame, "label", side, "top");
          const config = { variant: "symbol", places, ...frame };
          expect(Places.sideOf(config, "label", "top", true)).toBe(side);
        }
    });

    it("should put the item last and clear its nudge", () => {
      const places = placesOf({
        items: [
          { item: "label", side: "left", nudge: { x: 4, y: 4 } },
          { item: "readout", side: "right" },
        ],
      });
      expect(
        Places.move(places, Places.UPRIGHT, "label", "right", "top").items,
      ).toEqual([
        { item: "readout", side: "right", nudge: xy.ZERO },
        { item: "label", side: "right", nudge: xy.ZERO },
      ]);
    });

    it("should keep the order and the nudge of an item already on the side", () => {
      const places = placesOf({
        items: [
          { item: "label", side: "right", nudge: { x: 4, y: 4 } },
          { item: "readout", side: "right" },
        ],
      });
      const frame = { orientation: "top", mirrored: false } as const;
      expect(Places.move(places, frame, "label", "top", "top")).toBe(places);
    });

    it("should clear the place of an item that goes back to its start side", () => {
      const places = placesOf({
        items: [{ item: "label", side: "left" }],
        sides: [{ side: "top", direction: "x" }],
      });
      expect(Places.move(places, Places.UPRIGHT, "label", "top", "top")).toEqual({
        ...places,
        items: [],
      });
    });

    it("should be the start side for a center that the body cannot hold", () => {
      const places = placesOf({ items: [{ item: "label", side: "center" }] });
      const config = { variant: "tank", places };
      expect(Places.sideOf(config, "label", "top")).toBe("top");
      expect(Places.sideOf(config, "label", "top", true)).toBe("center");
    });
  });

  describe("write", () => {
    const dropped = (
      frame: Places.Frame,
      side: location.Outer,
      layout: Partial<Pick<Places.Side, "direction" | "align">> = {},
    ): Places.Side => ({
      ...arrange({}, frame)[side],
      ...layout,
      items: [READOUT, LABEL].map((item) => ({ item, nudge: { x: 7, y: -3 } })),
    });

    it("should draw each side as it was given, however the body turns", () => {
      for (const frame of FRAMES)
        for (const side of location.OUTER_LOCATIONS)
          for (const direction of ["x", "y"] as const)
            for (const align of ["start", "center", "end"] as const) {
              const given = dropped(frame, side, { direction, align });
              const drawn = arrange(Places.write(EMPTY, frame, [given]), frame)[side];
              // The control icon that nobody moved can start on the same side.
              const items = drawn.items.filter(({ item }) =>
                given.items.some((i) => i.item === item),
              );
              expect({ ...drawn, items }).toEqual(given);
            }
    });

    it("should store no layout for a side that draws as it starts", () => {
      const side = arrange({}).top;
      expect(Places.write(EMPTY, Places.UPRIGHT, [side])).toEqual(
        placesOf({ items: [{ item: "label", side: "top" }] }),
      );
    });

    it("should drop the layout of a side that loses its last item", () => {
      const places = placesOf({
        items: [{ item: "label", side: "right" }],
        sides: [{ side: "right", direction: "y", align: "end" }],
      });
      const empty = { ...arrange({}).right, items: [] };
      expect(Places.write(places, Places.UPRIGHT, [empty]).sides).toEqual([]);
    });

    it("should keep a hidden item after the item that it followed", () => {
      const places = placesOf({
        items: [
          { item: "label", side: "top" },
          { item: "readout", side: "top" },
          { item: "control", side: "top" },
        ],
      });
      const shown = Places.arrange([LABEL, CONTROL], places, Places.UPRIGHT, false).top;
      const { items } = Places.write(places, Places.UPRIGHT, [
        { ...shown, items: shown.items.toReversed() },
      ]);
      expect(items.map((i) => i.item)).toEqual(["control", "label", "readout"]);
    });

    it("should keep a hidden item in its order when the item before it leaves", () => {
      const places = placesOf({
        items: [
          { item: "control", side: "top" },
          { item: "label", side: "top" },
          { item: "readout", side: "top" },
        ],
      });
      const sides = Places.arrange([LABEL, CONTROL], places, Places.UPRIGHT, false);
      const to = { ...sides.left, items: [{ item: LABEL, nudge: xy.ZERO }] };
      const { items } = Places.drop(places, Places.UPRIGHT, sides, "label", to);
      expect(items.map((i) => `${i.item} ${i.side}`)).toEqual([
        "control top",
        "readout top",
        "label left",
      ]);
    });

    it("should store no item that is fixed", () => {
      const side = {
        ...arrange({}).bottom,
        items: [{ item: DELETED, nudge: xy.ZERO }],
      };
      expect(Places.write(EMPTY, Places.UPRIGHT, [side]).items).toEqual([]);
    });
  });

  describe("drop", () => {
    const label = { item: LABEL, nudge: xy.ZERO };
    const readout = { item: READOUT, nudge: xy.ZERO };

    it("should store the items of the side that the item leaves and of its new side", () => {
      const sides = arrange({});
      const to: Places.Side = { ...sides.right, align: "end", items: [readout] };
      expect(Places.drop(EMPTY, Places.UPRIGHT, sides, "readout", to)).toEqual(
        placesOf({
          items: [
            { item: "control", side: "bottom" },
            { item: "readout", side: "right" },
          ],
          sides: [{ side: "right", direction: "x", align: "end" }],
        }),
      );
    });

    it("should move no other item of a side laid out for another symbol", () => {
      const places = placesOf({ items: [{ item: "readout", side: "right" }] });
      const sides = arrange({ items: [{ item: "readout", side: "right" }] });
      const to = { ...sides.bottom, items: [readout, label] };
      const { items } = Places.drop(places, Places.UPRIGHT, sides, "label", to);
      expect(items.map((i) => `${i.item} ${i.side}`)).toEqual([
        "readout right",
        "label bottom",
        "control bottom",
      ]);
    });

    it("should return the same places for an item that the sides do not show", () => {
      const sides = Places.arrange([READOUT], EMPTY, Places.UPRIGHT, false);
      const to = { ...sides.left, items: [label] };
      expect(Places.drop(EMPTY, Places.UPRIGHT, sides, "label", to)).toBe(EMPTY);
    });
  });

  describe("nudge", () => {
    it("should add the offset to one item only", () => {
      const side = arrange({
        items: [
          { item: "label", side: "right", nudge: { x: 1, y: 2 } },
          { item: "readout", side: "right" },
        ],
      }).right;
      const { items } = Places.nudge(side, "label", { x: 10, y: -5 });
      expect(items.map((i) => i.nudge)).toEqual([{ x: 11, y: -3 }, xy.ZERO]);
    });
  });

  describe("reframe", () => {
    const places = placesOf({
      items: [
        { item: "readout", side: "left", nudge: { x: 7, y: -3 } },
        { item: "label", side: "left" },
        { item: "control", side: "top" },
      ],
      sides: [
        { side: "left", direction: "y", align: "start" },
        { side: "top", direction: "x", align: "end" },
      ],
    });

    // The key lists the sides in the order of the body, which its frame turns.
    const drawn = (p: schematic.Places, frame: Places.Frame): string[] =>
      Places.layoutKey(Places.arrange(ITEMS, p, frame, false))
        .split("|")
        .sort();

    it("should draw the same on a body with any other frame", () => {
      for (const from of FRAMES)
        for (const to of FRAMES) {
          const next = Places.reframe(places, from, to);
          expect(drawn(next, to)).toEqual(drawn(places, from));
        }
    });

    it("should return the same places for the same frame", () => {
      for (const frame of FRAMES)
        expect(Places.reframe(places, frame, { ...frame })).toBe(places);
    });
  });
});
