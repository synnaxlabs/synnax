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

import { Part } from "@/schematic/node/common/part";

const on = (tube: number) => new Map([["1", tube]]);

const config = (
  fields: Partial<schematic.SymbolNodeConfig> = {},
): schematic.SymbolNodeConfig =>
  schematic.symbolNodeConfigZ.parse({
    variant: "symbol",
    spec: { type: "builtin", name: "thermowell" },
    ...fields,
  });

describe("Part.define", () => {
  it("should put the handles where its ports name, at any pipe", () => {
    const { spec, draw, linePart, ownEnds } = Part.define("cap", Part.END);
    expect(spec.handles.map(({ key, orientation }) => [key, orientation])).toEqual([
      ["1", "left"],
    ]);
    expect(draw(on(20)).handles.map(({ key }) => key)).toEqual(["1"]);
    expect(draw(on(20)).drawing.markup).not.toBe(spec.drawing.markup);
    expect({ linePart, ownEnds }).toEqual({ linePart: true, ownEnds: true });
  });
});

describe("Part.defineWell", () => {
  const well = Part.defineWell();
  const depthOf = (fields: Partial<schematic.SymbolNodeConfig>, tube?: number) =>
    well.dimensions?.(config(fields), tube == null ? undefined : on(tube))[0];

  it("should read only the probe depth", () => {
    expect(well.settings).toEqual(["probeDepth"]);
    expect(well.draw(on(10), 1, config())).toEqual(well.spec);
    expect(well.draw(on(10), 1, config({ probeDepth: 3 }))).not.toEqual(well.spec);
  });

  it("should reach past the center of the pipe with no depth set", () => {
    expect(depthOf({}, 10)?.value).toBeGreaterThan(5);
    expect(depthOf({}, 20)?.value).toBeGreaterThan(10);
  });

  it("should stop a deep probe at the far wall of its pipe", () => {
    expect(depthOf({ probeDepth: 400 })).toMatchObject({ value: 400 });
    expect(depthOf({ probeDepth: 400 }, 10)).toMatchObject({ value: 10, max: 10 });
    expect(depthOf({ probeDepth: 400, scale: 2 }, 10)).toMatchObject({ value: 5 });
  });
});
