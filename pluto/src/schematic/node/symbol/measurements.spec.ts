// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { beginEdit, measurementsOf } from "@/schematic/node/symbol/measurements";

const probe = (scale: number, probeDepth?: number): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "temperature_transmitter" },
    scale,
    probeDepth,
  });

describe("editing probe depth", () => {
  const pipes = (node: string) => new Map([["1", node === "a" ? 6 : 20]]);
  const targets = () =>
    measurementsOf(
      new Map([
        ["a", probe(1, 5)],
        ["b", probe(2, 3)],
      ]),
      pipes,
    );

  it("snaps drags in displayed pixels and restores fractional starting lengths", () => {
    const configs = new Map([
      ["a", probe(1, 3.6)],
      ["b", probe(1.25, 5)],
    ]);
    const inputs = measurementsOf(configs, pipes);
    expect(inputs.map((t) => t.value)).toEqual([4, 6]);
    const edit = beginEdit(inputs);
    expect(edit(0.4, true).updates.map(({ next }) => next)).toEqual([
      ...configs.values(),
    ]);
    const moved = edit(0.6, true);
    expect(moved.value).toBe(1);
    expect(moved.updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 5 },
      { probeDepth: 5.6 },
    ]);
    expect(edit(0, true).updates.map(({ next }) => next)).toEqual([
      ...configs.values(),
    ]);
  });

  it("rounds typed lengths before converting them to each symbol's scale", () => {
    const { updates } = beginEdit(targets())(4.5, false);
    expect(updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 5 },
      { probeDepth: 2.5 },
    ]);
  });

  it("keeps edits inside scaled limits", () => {
    const [input] = measurementsOf(new Map([["a", probe(1.4, 1)]]), pipes);
    expect(input.limits).toEqual({ lower: 2, upper: 6 });
    expect(input.value).toBe(2);
    expect(beginEdit([input])(-5, false).updates[0].next).toMatchObject({
      probeDepth: 2 / 1.4,
    });
  });

  it("keeps the exact maximum when converting back to unit scale", () => {
    const [input] = measurementsOf(new Map([["a", probe(1.13)]]), () => new Map());
    expect(input.limits.upper).toBe(11300);
    expect(beginEdit([input])(11300, false).updates[0].next).toMatchObject({
      probeDepth: 10000,
    });
  });

  it("stops the whole drag at the first limit and preserves offsets", () => {
    const change = beginEdit(targets());
    const first = change(10, true);
    expect(first.value).toBe(1);
    expect(first.updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 6 },
      { probeDepth: 3.5 },
    ]);
    const back = change(-3, true);
    expect(back.updates.map(({ base }) => base)).toEqual(
      first.updates.map(({ next }) => next),
    );
    expect(back.updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 2 },
      { probeDepth: 1.5 },
    ]);
  });

  it("applies a typed depth independently up to each pipe's width", () => {
    const { updates } = beginEdit(targets())(12, false);
    expect(updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 6 },
      { probeDepth: 6 },
    ]);
  });

  it("leaves a mixed selection in place when no common drag fits", () => {
    const configs = new Map([
      ["a", probe(4)],
      ["b", probe(1, 3)],
    ]);
    const edit = beginEdit(measurementsOf(configs, pipes));
    const drag = edit(-6, true);
    expect(drag.value).toBe(0);
    expect(drag.updates.map(({ next }) => next)).toEqual([...configs.values()]);
    expect(edit(5, false).updates.map(({ next }) => next)).toMatchObject([
      { probeDepth: 1.25 },
      { probeDepth: 5 },
    ]);
  });

  it("restores an implicit depth after a canceled drag on a thin pipe", () => {
    const config = probe(4);
    const inputs = measurementsOf(new Map([["a", config]]), pipes);
    expect(inputs[0].value).toBe(11);
    expect(inputs[0].limits.upper).toBe(6);
    const change = beginEdit(inputs);
    const short = change(-1, true);
    expect(short.value).toBe(0);
    expect(short.updates[0].next).toEqual(config);
    const first = change(-5, true);
    expect(first.value).toBe(-5);
    expect(first.updates[0].next).toMatchObject({ probeDepth: 1.5 });
    const canceled = change(0, true);
    expect(canceled.updates[0].base).toEqual(first.updates[0].next);
    expect(canceled.updates[0].next).toEqual(config);
  });
});

describe("editing impeller spacing", () => {
  it("starts a drag at the last whole pixel below a fractional maximum", () => {
    const config = schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "two_impeller_agitator" },
      scale: 1.25,
      shaftLength: 58.4,
      impellerSpacing: 48.4,
    });
    const inputs = measurementsOf(new Map([["a", config]]), () => new Map());
    const spacing = inputs.find((t) => t.field === "impellerSpacing")!;
    expect(spacing.limits.upper).toBe(60);
    expect(spacing.value).toBe(60);
    const edit = beginEdit([spacing]);
    expect(edit(-1, true).updates[0].next).toMatchObject({
      impellerSpacing: 59 / 1.25,
    });
    expect(edit(0, true).updates[0].next).toEqual(config);
  });

  it("omits a length when no whole pixel fits between its limits", () => {
    const config = schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "two_impeller_agitator" },
      scale: 0.75,
      shaftLength: 20,
      impellerSpacing: 10,
    });
    const inputs = measurementsOf(new Map([["a", config]]), () => new Map());
    expect(inputs.map((t) => t.field)).toEqual(["shaftLength", "impellerDiameter"]);
  });
});

describe("editing coil size", () => {
  it("accepts the visible turn count when changing tube size on a shrunken coil", () => {
    const config = schematic.symbolNodeConfigZ.parse({
      variant: "symbol",
      spec: { type: "builtin", name: "immersion_coil" },
      turns: 6,
      tubeSize: 2,
    });
    const [turns, size] = measurementsOf(new Map([["a", config]]), () => new Map());
    expect(turns.value).toBe(4);
    expect(size.limits.upper).toBe(2);
    const edit = beginEdit([size]);
    const { updates } = edit(1, false);
    expect(updates[0].next).toMatchObject({ turns: 4, tubeSize: 1 });
    expect(edit(0, true).updates[0].next).toEqual(config);
  });
});
