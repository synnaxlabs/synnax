// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it, vi } from "vitest";

import { Custom } from "@/schematic/node/common/custom";

const config = (stackHeight?: number): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "vent_stack" },
    stackHeight,
  });

const setup = () => {
  const draw = vi.fn<Custom.DrawLinePart>((tube) =>
    Custom.createBuiltin({
      svg: `<svg data-tube="${tube}"/>`,
      handles: [
        { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
        { key: "2", position: { x: 1, y: 0.5 }, orientation: "right" },
      ],
    }),
  );
  const part = Custom.createLinePart(draw, (c) => c.stackHeight);
  draw.mockClear();
  return { draw, part };
};

describe("Custom.widest", () => {
  it("should give the width of the widest pipe, or none for no pipe", () => {
    const tubes = new Map([
      ["1", 6],
      ["2", 14],
    ]);
    expect(Custom.widest(tubes)).toBe(14);
    expect(Custom.widest(new Map())).toBeUndefined();
    expect(Custom.widest()).toBeUndefined();
  });
});

describe("Custom.createLinePart", () => {
  it("should draw its spec with no pipe and no length, at any scale", () => {
    const { draw, part } = setup();
    expect(part.draw()).toBe(part.spec);
    expect(part.draw(new Map(), 2, config())).toBe(part.spec);
    expect(draw).not.toHaveBeenCalled();
  });

  it("should draw for the widest of its pipes at the scale of the node", () => {
    const { draw, part } = setup();
    const tubes = new Map([
      ["1", 6],
      ["2", 14],
    ]);
    part.draw(tubes, 2);
    expect(draw).toHaveBeenCalledExactlyOnceWith(14, 2, tubes, undefined);
  });

  it("should draw a length with no pipe at unit scale", () => {
    const { draw, part } = setup();
    part.draw(undefined, 2, config(80));
    expect(draw).toHaveBeenCalledExactlyOnceWith(undefined, 1, undefined, 80);
  });

  it("should draw once for the same pipes, scale, and length", () => {
    const { draw, part } = setup();
    const at = (one: number, two: number, scale = 1, length?: number) =>
      part.draw(
        new Map([
          ["1", one],
          ["2", two],
        ]),
        scale,
        config(length),
      );
    expect(at(6, 14)).toBe(at(6, 14));
    expect(draw).toHaveBeenCalledOnce();
    // The same widest pipe on the other handle can draw another adapter.
    for (const other of [at(14, 6), at(6, 14, 2), at(6, 14, 1, 80)])
      expect(other).not.toBe(at(6, 14));
  });
});
