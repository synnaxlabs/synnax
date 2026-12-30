// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Labels } from "@/schematic/edge/common/lines/labels";

const lookOf = (size: number): Labels.Label["look"] => ({ size, weight: 400 });

const line = (
  key: string,
  points: xy.XY[],
  text?: string,
  {
    ends = [`${key}:source`, `${key}:target`],
    positions = [],
    size = 10,
  }: { ends?: [string, string]; positions?: number[]; size?: number } = {},
): Labels.Labeled => ({
  key,
  points,
  width: 10,
  ends,
  label:
    text == null
      ? undefined
      : {
          text,
          look: lookOf(size),
          positions: positions.map((along) => ({ along, below: false })),
        },
});

const run = (
  key: string,
  y: number,
  length: number,
  text?: string,
  opts?: Parameters<typeof line>[3],
): Labels.Labeled =>
  line(
    key,
    [
      { x: 0, y },
      { x: length, y },
    ],
    text,
    opts,
  );

describe("Labels.place", () => {
  it("should write a label above the middle of its line", () => {
    const { labels, groups } = Labels.place([run("a", 100, 200, "N2")], []);
    expect(labels).toEqual(
      new Map([
        [
          "a",
          [
            {
              text: "N2",
              look: lookOf(10),
              at: { x: 100, y: 88 },
              angle: 0,
              along: 0.5,
              below: false,
              index: -1,
              group: "a",
              copies: 1,
            },
          ],
        ],
      ]),
    );
    expect(groups).toEqual(new Map([["a", "a"]]));
  });

  it("should write a larger label further from its line", () => {
    const flat = [
      { x: 0, y: 100 },
      { x: 200, y: 100 },
    ];
    const [label] = Labels.place([line("a", flat, "N2", { size: 20 })], []).labels.get(
      "a",
    )!;
    expect(label.look.size).toEqual(20);
    expect(label.at).toEqual({ x: 100, y: 86 });
  });

  it("should write a label once for lines with the same text that meet", () => {
    const a = run("a", 100, 100, "N2", { ends: ["s", "valve"] });
    const b = run("b", 300, 300, "N2", { ends: ["valve", "t"] });
    const { labels, groups } = Labels.place([a, b], []);
    expect([...labels.keys()]).toEqual(["b"]);
    expect(groups).toEqual(
      new Map([
        ["a", "a"],
        ["b", "a"],
      ]),
    );
  });

  it("should write a label on each line with the same text that does not meet", () => {
    const { labels } = Labels.place(
      [run("a", 100, 200, "N2"), run("b", 300, 200, "N2")],
      [],
    );
    expect([...labels.keys()].sort()).toEqual(["a", "b"]);
  });

  it("should keep lines that meet apart when their texts differ", () => {
    const a = run("a", 100, 200, "N2", { ends: ["s", "valve"] });
    const b = run("b", 300, 200, "He", { ends: ["valve", "t"] });
    expect([...Labels.place([a, b], []).labels.keys()]).toEqual(["a", "b"]);
  });

  it("should move a label to the next line when its own has no clear spot", () => {
    const a = run("a", 100, 100, "N2", { ends: ["s", "valve"] });
    const b = run("b", 300, 300, "N2", { ends: ["valve", "t"] });
    const obstacle = box.construct({ x: -10, y: 270 }, { width: 320, height: 60 });
    expect(Labels.place([a, b], [obstacle]).labels.get("a")?.[0].at).toEqual({
      x: 50,
      y: 88,
    });
  });

  it("should move a label below its line when its whole part is blocked above", () => {
    const obstacle = box.construct({ x: -10, y: 75 }, { width: 220, height: 20 });
    const [label] = Labels.place([run("a", 100, 200, "N2")], [obstacle]).labels.get(
      "a",
    )!;
    expect(label.at).toEqual({ x: 100, y: 120 });
  });

  it("should slide a label along its part when both sides are blocked", () => {
    const obstacle = box.construct({ x: 90, y: 75 }, { width: 20, height: 50 });
    const [label] = Labels.place([run("a", 100, 200, "N2")], [obstacle]).labels.get(
      "a",
    )!;
    expect(label.at).toEqual({ x: 124, y: 88 });
  });

  describe("placed copies", () => {
    const ACROSS = [
      { x: 0, y: 100 },
      { x: 200, y: 100 },
    ];
    const obstacle = box.construct({ x: 90, y: 75 }, { width: 20, height: 20 });

    it("should keep a placed copy on its side even where something covers it", () => {
      const labeled = line("a", ACROSS, "N2", { positions: [0.5] });
      const [label] = Labels.place([labeled], [obstacle]).labels.get("a")!;
      expect(label.at).toEqual({ x: 100, y: 88 });
      expect(label.below).toBe(false);
    });

    it("should write a copy below its line when a person put it there", () => {
      const labeled: Labels.Labeled = {
        ...line("a", ACROSS),
        label: {
          text: "N2",
          look: lookOf(10),
          positions: [{ along: 0.5, below: true }],
        },
      };
      const [label] = Labels.place([labeled], []).labels.get("a")!;
      expect(label.at).toEqual({ x: 100, y: 120 });
      expect(label.below).toBe(true);
    });
  });

  it("should keep a label off another line", () => {
    const crossing = line("c", [
      { x: 100, y: 0 },
      { x: 100, y: 95 },
    ]);
    const bent = line(
      "a",
      [
        { x: 0, y: 100 },
        { x: 200, y: 100 },
        { x: 200, y: 400 },
      ],
      "N2",
    );
    const [label] = Labels.place([bent, crossing], []).labels.get("a")!;
    expect(label.at.x).toBeCloseTo(112);
    expect(label.at.y).toBeCloseTo(88);
  });

  it("should turn a label to read up a vertical line, on its left", () => {
    const upright = line(
      "a",
      [
        { x: 100, y: 0 },
        { x: 100, y: 200 },
      ],
      "N2",
    );
    const [label] = Labels.place([upright], []).labels.get("a")!;
    expect(label.angle).toEqual(-90);
    expect(label.at.x).toBeCloseTo(88);
    expect(label.at.y).toBeCloseTo(100);
  });

  it("should prefer a horizontal part to a longer vertical one", () => {
    const bent = line(
      "a",
      [
        { x: 0, y: 0 },
        { x: 120, y: 0 },
        { x: 120, y: 400 },
      ],
      "N2",
    );
    const [label] = Labels.place([bent], []).labels.get("a")!;
    expect(label.angle).toEqual(0);
    expect(label.at).toEqual({ x: 60, y: -12 });
  });

  it("should still write a label when no part has clear room", () => {
    const [label] = Labels.place([run("a", 100, 50, "N2")], []).labels.get("a")!;
    expect(label.at).toEqual({ x: 25, y: 88 });
  });

  it("should write each copy a person placed, and no other", () => {
    const a = run("a", 100, 200, "N2", {
      ends: ["s", "valve"],
      positions: [0.25, 0.75],
    });
    const b = run("b", 300, 300, "N2", { ends: ["valve", "t"] });
    const { labels } = Labels.place([a, b], []);
    expect([...labels.keys()]).toEqual(["a"]);
    expect(labels.get("a")!.map((l) => [l.at.x, l.index, l.copies])).toEqual([
      [50, 0, 2],
      [150, 1, 2],
    ]);
  });

  it("should keep a placed copy on one part, clear of its corner", () => {
    const bent = line(
      "a",
      [
        { x: 0, y: 0 },
        { x: 100, y: 0 },
        { x: 100, y: 100 },
      ],
      "N2",
      { positions: [0.49] },
    );
    const [label] = Labels.place([bent], []).labels.get("a")!;
    expect(label.angle).toEqual(0);
    expect(label.at.x).toBeCloseTo(89.8);
    expect(label.along).toBeCloseTo(0.449);
  });

  it("should write no label for a line without one", () => {
    expect(Labels.place([run("a", 100, 200)], [])).toEqual({
      labels: new Map(),
      groups: new Map(),
    });
  });
});

describe("Labels.alongOf", () => {
  const bent = [
    { x: 0, y: 0 },
    { x: 100, y: 0 },
    { x: 100, y: 100 },
  ];

  it("should measure the nearest point of a line from its start", () => {
    expect(Labels.alongOf(bent, { x: 50, y: 10 })).toBeCloseTo(0.25);
    expect(Labels.alongOf(bent, { x: 120, y: 50 })).toBeCloseTo(0.75);
  });

  it("should stop at the ends of a line", () => {
    expect(Labels.alongOf(bent, { x: -40, y: 0 })).toEqual(0);
    expect(Labels.alongOf(bent, { x: 100, y: 300 })).toEqual(1);
  });
});

describe("Labels.belowOf", () => {
  const bent = [
    { x: 0, y: 0 },
    { x: 100, y: 0 },
    { x: 100, y: 100 },
  ];

  it("should put a point under a horizontal part below it", () => {
    expect(Labels.belowOf(bent, { x: 50, y: -10 })).toBe(false);
    expect(Labels.belowOf(bent, { x: 50, y: 10 })).toBe(true);
  });

  it("should put a point right of a vertical part below it", () => {
    expect(Labels.belowOf(bent, { x: 90, y: 60 })).toBe(false);
    expect(Labels.belowOf(bent, { x: 110, y: 60 })).toBe(true);
  });

  it("should read a line the same way in both directions", () => {
    const reversed = bent.toReversed();
    expect(Labels.belowOf(reversed, { x: 50, y: 10 })).toBe(true);
    expect(Labels.belowOf(reversed, { x: 110, y: 60 })).toBe(true);
  });
});

describe("Labels.areaOf", () => {
  const areaOf = (angle: number) =>
    Labels.areaOf({
      text: "N2",
      look: lookOf(10),
      at: { x: 100, y: 88 },
      angle,
      along: 0.5,
      below: false,
      index: -1,
      group: "a",
      copies: 1,
    });

  it("should center the text on its spot, above the baseline", () => {
    const { left, right, top, bottom } = areaOf(0);
    expect((left + right) / 2).toBeCloseTo(100);
    expect(right - left).toBeCloseTo(Labels.spanOf({ text: "N2", look: lookOf(10) }));
    expect(top).toBeLessThan(88);
    expect(bottom).toBeGreaterThanOrEqual(88);
    expect(88 - top).toBeGreaterThan(bottom - 88);
  });

  it("should turn with a label that reads up a line", () => {
    const flat = areaOf(0);
    const turned = areaOf(-90);
    expect(turned.bottom - turned.top).toBeCloseTo(flat.right - flat.left);
    expect(turned.right - turned.left).toBeCloseTo(flat.bottom - flat.top);
    expect((turned.top + turned.bottom) / 2).toBeCloseTo(88);
  });
});
