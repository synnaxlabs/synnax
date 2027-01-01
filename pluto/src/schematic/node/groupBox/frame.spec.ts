// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { box, color, xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";

const { createConfig, fitsNames, frameOf, isSeen, labelOf, paddingOf, withIconRoom } =
  Node.GroupBox;

const RED = { type: "fixed", value: color.construct("#ff0000") } as const;
const HIDDEN = schematic.labelConfigZ.parse({ hidden: true });
const ROW = schematic.groupLayoutZ.parse({ type: "row", gap: 10 });
const WALL = schematic.wallZ.parse({
  kind: "scope",
  outline: { type: "builtin", name: "rectangle" },
  dimensions: { width: 200, height: 100 },
});

const part = (key: string, x: number, y: number, width = 40, height = 40) => ({
  key,
  box: box.construct({ x, y }, { width, height }),
});

describe("GroupBox.paddingOf", () => {
  it.each([
    ["a plain group", {}, 0],
    ["a group with a fill", { fillColor: RED }, 16],
    ["a group with a border", { strokeColor: RED }, 16],
    ["a layout alone", { layout: ROW }, 0],
  ])("should give %s %#", (_, fields, want) => {
    expect(paddingOf(createConfig(fields))).toEqual({
      top: want,
      right: want,
      bottom: want,
      left: want,
    });
  });

  it("should give the padding that the group sets", () => {
    const padding = { top: 1, right: 2, bottom: 3, left: 4 };
    expect(paddingOf(createConfig({ padding, fillColor: RED }))).toEqual(padding);
  });

  it("should keep the room of an assembly, whatever it sets", () => {
    expect(
      paddingOf(
        createConfig({
          assembly: true,
          padding: { top: 1, right: 2, bottom: 3, left: 4 },
        }),
      ),
    ).toEqual({ top: 40, right: 20, bottom: 20, left: 20 });
  });
});

describe("GroupBox.withIconRoom", () => {
  const reach = { above: 18, below: 6, left: 5, right: 7 };

  it("should keep what the part draws when it has no control icon", () => {
    expect(withIconRoom(reach)).toEqual(reach);
  });

  it("should keep room for a control icon on its side", () => {
    expect(withIconRoom(reach, "bottom")).toEqual({ ...reach, below: 24 });
    expect(withIconRoom(reach, "top")).toEqual({ ...reach, above: 24 });
  });

  it("should keep only the room of the icon before the canvas reads the part", () => {
    expect(withIconRoom(undefined, "bottom")).toEqual({
      above: 0,
      below: 24,
      left: 0,
      right: 0,
    });
  });
});

describe("GroupBox.labelOf", () => {
  it("should draw the name, or the text of the label", () => {
    expect(labelOf(createConfig(), "Fuel")).toEqual("Fuel");
    const label = schematic.labelConfigZ.parse({ text: "Oxidizer" });
    expect(labelOf(createConfig({ label }), "Fuel")).toEqual("Oxidizer");
  });

  it("should draw none for a hidden label, a container, and an assembly", () => {
    expect(labelOf(createConfig({ label: HIDDEN }), "Fuel")).toEqual("");
    expect(labelOf(createConfig({ wall: WALL }), "Fuel")).toEqual("");
    expect(labelOf(createConfig({ assembly: true }), "Fuel")).toEqual("");
  });
});

describe("GroupBox.isSeen", () => {
  it.each([
    ["a group with no name", {}, "", false],
    ["a group with a name", {}, "Fuel", true],
    ["a hidden label", { label: HIDDEN }, "Fuel", false],
    ["a fill", { fillColor: RED }, "", true],
    ["a border", { strokeColor: RED }, "", true],
    ["a layout", { layout: ROW }, "", false],
    ["an assembly", { assembly: true }, "Fuel", false],
  ])("should tell it of %s", (_, fields, name, want) => {
    expect(isSeen(createConfig(fields), name)).toBe(want);
  });
});

describe("GroupBox.fitsNames", () => {
  it.each([
    ["a new group", {}, true],
    ["a group with no label", { label: HIDDEN }, false],
    ["a fill", { label: HIDDEN, fillColor: RED }, true],
    ["a border", { label: HIDDEN, strokeColor: RED }, true],
    ["a layout", { label: HIDDEN, layout: ROW }, true],
    ["a container", { wall: WALL, fillColor: RED }, false],
    ["an assembly", { assembly: true, layout: ROW }, false],
  ])("should tell it of %s", (_, fields, want) => {
    expect(fitsNames(createConfig(fields))).toBe(want);
  });
});

describe("GroupBox.frameOf", () => {
  const base = { name: "", position: xy.ZERO };

  it("should put a group that 0.62 stored around the bodies of its parts", () => {
    const config = createConfig({
      label: HIDDEN,
      padding: { top: 40, right: 20, bottom: 20, left: 20 },
    });
    const { box: b } = frameOf({
      config,
      name: "Old name",
      position: { x: -20, y: -40 },
      parts: [part("a", 0, 0), part("b", 100, 60)],
      label: { width: 500, height: 30 },
    });
    expect(b).toEqual(box.construct({ x: -20, y: -40 }, { width: 180, height: 160 }));
  });

  it("should draw the label above the padding and keep the left edge", () => {
    const parts = [part("a", 0, 0), part("b", 100, 60)];
    const config = createConfig({ fillColor: RED });
    const position = { x: -16, y: -16 };
    const plain = frameOf({ config, name: "", position, parts });
    expect(plain.box).toEqual(
      box.construct({ x: -16, y: -16 }, { width: 172, height: 132 }),
    );
    const label = { width: 60, height: 24 };
    const named = frameOf({ config, name: "Fuel", position, parts, label });
    expect(named.box).toEqual(
      box.construct({ x: -16, y: -46 }, { width: 172, height: 162 }),
    );
  });

  it("should widen to a label that is wider than the parts", () => {
    const { box: b, content } = frameOf({
      ...base,
      config: createConfig(),
      name: "A long name",
      parts: [part("a", 0, 0)],
      label: { width: 120, height: 24 },
    });
    expect(box.width(b)).toBe(120);
    expect(box.width(content)).toBe(40);
  });

  it("should hold a name that is wider than its part", () => {
    const named = {
      ...part("a", 0, 0),
      reach: { above: 18, below: 0, left: 25, right: 25 },
    };
    const { box: b } = frameOf({
      ...base,
      config: createConfig({ fillColor: RED }),
      parts: [named],
    });
    expect(box.width(b)).toBe(16 + 25 + 40 + 25 + 16);
  });

  it("should fit a live value that outgrows its place", () => {
    const config = createConfig({ layout: ROW });
    const { box: b, gaps } = frameOf({
      ...base,
      config,
      parts: [part("a", 0, 0), part("b", 50, 0, 90)],
    });
    expect(b).toEqual(box.construct(xy.ZERO, { width: 140, height: 40 }));
    expect(gaps.map((g) => g.box)).toEqual([
      box.construct({ x: 40, y: 0 }, { width: 10, height: 40 }),
    ]);
  });

  it("should keep the place of a held part, and not follow the pointer", () => {
    const config = createConfig({ layout: ROW });
    const { box: b, body } = frameOf({
      ...base,
      config,
      parts: [part("a", 0, 0), part("b", 300, 500)],
      held: new Set(["b"]),
    });
    expect(b).toEqual(box.construct(xy.ZERO, { width: 90, height: 40 }));
    expect(body).toEqual(b);
  });

  it("should fit the names and the tees of its parts, but not in its body", () => {
    const named = {
      ...part("a", 0, 0),
      reach: { above: 18, below: 0, left: 0, right: 0 },
    };
    const tee = { ...part("tee", 0, 60), tee: true };
    const config = createConfig();
    const { box: b, body } = frameOf({ ...base, config, parts: [named, tee] });
    expect(b).toEqual(box.construct({ x: 0, y: -18 }, { width: 40, height: 118 }));
    expect(body).toEqual(named.box);
    const alone = frameOf({ ...base, config, parts: [tee] });
    expect(alone.body).toEqual(alone.box);
  });

  it("should give a group with no parts a size that a person can see", () => {
    const { box: b } = frameOf({
      ...base,
      config: createConfig({ layout: ROW }),
      parts: [],
    });
    expect(b).toEqual(box.construct(xy.ZERO, { width: 40, height: 60 }));
  });
});
