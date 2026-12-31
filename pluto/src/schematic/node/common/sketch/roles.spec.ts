// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";

const drawingOf = (...classes: string[]): string =>
  classes.map((c) => Sketch.fill("M0 0H1V1Z", Sketch.REST, c)).join("");

describe("Sketch.looksOf", () => {
  const WALL: Sketch.Role = ["wall", "w", "Walls", { stroke: Custom.NODE }];
  const LAMP: Sketch.Role = [
    "lamp",
    "l",
    "Lamp",
    { key: "rim", stroke: Custom.ENTRY },
    { fill: Custom.ENTRY },
  ];

  it("should return a part and a look for each role in the drawing", () => {
    expect(Sketch.looksOf(drawingOf("wall"), [WALL, LAMP])).toEqual({
      parts: [{ key: "w", name: "Walls", selectors: [".wall"] }],
      looks: [{ key: "w", part: "w", stroke: Custom.NODE }],
    });
  });

  it("should give a look its own key when its role sets one", () => {
    expect(Sketch.looksOf(drawingOf("lamp"), [LAMP]).looks).toEqual([
      { key: "rim", part: "l", stroke: Custom.ENTRY },
      { key: "l", part: "l", fill: Custom.ENTRY },
    ]);
  });

  it("should keep the order of the roles, not of the drawing", () => {
    const { parts } = Sketch.looksOf(drawingOf("lamp", "wall"), [WALL, LAMP]);
    expect(parts.map(({ key }) => key)).toEqual(["w", "l"]);
  });

  it("should return nothing for a drawing that holds no role", () => {
    expect(Sketch.looksOf(drawingOf(), [WALL])).toEqual({ parts: [], looks: [] });
  });
});

describe("Sketch.move", () => {
  it("should give each offset as a share of the size of the drawing", () => {
    expect(Sketch.move([-5, 0], [10, 6], { width: 40, height: 24 })).toEqual({
      type: "move",
      state: Custom.VALUE,
      from: { x: -0.125, y: 0 },
      to: { x: 0.25, y: 0.25 },
    });
  });

  it("should round a share to a millionth of the drawing", () => {
    expect(Sketch.move([0, 0], [1, 0], { width: 3, height: 1 })).toMatchObject({
      to: { x: 0.333333, y: 0 },
    });
  });
});

describe("Sketch.BEHAVIORS", () => {
  const specOf = (behavior: Sketch.Behavior): schematic.symbol.Spec =>
    Sketch.createBuiltin(
      Sketch.layout({ shapes: drawingOf(), x0: 0, x1: 10, y0: 0, y1: 10 }),
      Sketch.BEHAVIORS[behavior],
    );

  it.each<[behavior: Sketch.Behavior, state?: string]>([
    ["still"],
    ["machine", "enumeration"],
    ["switch", "enumeration"],
    ["report", "enumeration"],
    ["light", "enumeration"],
    ["reading", "number"],
  ])("should give %s the state it shows", (behavior, state) => {
    expect(specOf(behavior).states.map(({ type }) => type)).toEqual(
      state == null ? [] : [state],
    );
  });

  it("should let only a machine and a switch take commands and clicks", () => {
    const taking = record.keys(Sketch.BEHAVIORS).filter((behavior) => {
      const { commands, interactions } = specOf(behavior);
      return commands.length > 0 && interactions.length > 0;
    });
    expect(taking).toEqual(["machine", "switch"]);
  });
});
