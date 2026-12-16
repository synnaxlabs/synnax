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

  it("restores an implicit depth after a canceled drag on a thin pipe", () => {
    const config = probe(4);
    const change = beginEdit(measurementsOf(new Map([["a", config]]), pipes));
    const first = change(-2, true);
    const canceled = change(0, true);
    expect(canceled.updates[0].base).toEqual(first.updates[0].next);
    expect(canceled.updates[0].next).toEqual(config);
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
