// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { resolveBuiltin } from "@/schematic/node/symbol/resolve";
import { Tube } from "@/schematic/tube";

describe("Pipe openings", () => {
  it.each([
    ["gas_generator", ["1", "2", "3"]],
    ["thruster", ["1", "3", "4"]],
    ["injector", ["1", "2"]],
    ["igniter", ["2", "3", "4"]],
    ["turbopump", ["1", "2", "3", "4", "5", "6"]],
    ["vent_stack", ["1"]],
    ["flare_stack", ["1"]],
    ["chiller", ["1", "2"]],
    ["rotary_mixer", ["1", "2"]],

    ["vacuum_chamber", ["1"]],
    ["vacuum_gauge", ["1"]],
    ["cryopump", ["1"]],
    ["ion_pump", ["1"]],
    ["cold_trap", ["1", "2"]],
    ["residual_gas_analyzer", ["1"]],
    ["leak_detector", ["1"]],
    ["dilution_unit", ["1", "2"]],
    ["radiation_shield", ["1", "2"]],
    ["phase_separator", ["1", "2", "3"]],
  ] as const)("should fit %s without moving a port", (name, keys) => {
    const base = resolveBuiltin(name).spec!;
    for (const scale of [0.5, 1, 2])
      for (const key of keys) {
        const drawings = Tube.WIDTHS.map((width) => {
          const tubes = new Map(keys.map((k) => [k, k === key ? width : 20]));
          const spec = resolveBuiltin(name, tubes, scale).spec!;
          if (scale >= 1) expect(spec.handles).toEqual(base.handles);
          return spec.drawing.markup;
        });
        expect(new Set(drawings).size, key).toBe(Tube.WIDTHS.length);
      }
  });
});
