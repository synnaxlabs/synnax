// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { Custom } from "@/schematic/node/common/custom";
import { Valves } from "@/schematic/node/valves";

type Handles = Record<string, location.Outer>;

const LINE: Handles = { "1": "left", "2": "right" };
const ANGLED: Handles = { "1": "bottom", "2": "right" };
const THREE_WAY: Handles = { "1": "bottom", "2": "left", "3": "right" };
const COIL: Handles = { ...LINE, "3": "left", "4": "top", "5": "right" };

/**
 * SHIPPED are the handles of each valve that had its own drawing before the valves
 * came from a body and an actuator. Stored lines attach to these keys.
 */
const SHIPPED: Record<string, Handles> = {
  angled_relief_valve: ANGLED,
  angled_spring_loaded_relief_valve: ANGLED,
  angled_valve: ANGLED,
  ball_valve: LINE,
  breather_valve: LINE,
  butterfly_valve_one: LINE,
  butterfly_valve_two: LINE,
  check_valve: LINE,
  check_valve_with_arrow: LINE,
  electric_regulator: COIL,
  electric_regulator_motorized: {
    "1": "left",
    "2": "left",
    "3": "right",
    "4": "top",
    "5": "right",
    "6": "left",
    "7": "right",
  },
  four_way_valve: { ...LINE, "3": "top", "4": "bottom" },
  gate_valve: LINE,
  iso_check_valve: LINE,
  manual_valve: LINE,
  needle_valve: LINE,
  normally_open_solenoid_valve: COIL,
  regulator: { ...LINE, "3": "top" },
  regulator_manual: { "1": "top", "2": "left", "3": "right" },
  relief_valve: LINE,
  solenoid_valve: COIL,
  spring_loaded_relief_valve: LINE,
  three_way_ball_valve: THREE_WAY,
  three_way_valve: THREE_WAY,
  valve: LINE,
};

describe("Valves.NAMES", () => {
  // The symbols toolbar builds an item for each built-in from its names when it loads.
  it("should name each built-in valve, and nothing else", () => {
    expect(Object.keys(Valves.NAMES).sort()).toEqual(
      Object.keys(Valves.BUILTINS).sort(),
    );
  });
});

describe("Valves.BUILTINS", () => {
  const cryogenic = Object.keys(Valves.BUILTINS).filter((n) =>
    n.endsWith("_cryogenic"),
  );

  it.each(cryogenic)("should start the bonnet of %s no lower than its stem", (name) => {
    const { drawing } = Valves.BUILTINS[name];
    const markup = drawing.type === "svg" ? drawing.markup : "";
    // The stem runs from y0 to the bonnet's base, then the bonnet's sides rise.
    const match = /M0 (-?[\d.]+)V(-?[\d.]+)M-4 \2V/.exec(markup);
    expect(match).not.toBeNull();
    expect(Number(match![2])).toBeLessThanOrEqual(Number(match![1]));
  });

  it.each(Object.entries(SHIPPED))(
    "should keep the handle keys and sides of %s",
    (name, handles) => {
      const spec = Valves.BUILTINS[name];
      expect(
        Object.fromEntries(spec.handles.map((h) => [h.key, h.orientation])),
      ).toEqual(handles);
    },
  );
});

describe("Valves.SIZED", () => {
  const PIPE: Custom.Tubes = new Map([["1", 10]]);

  it("should draw a valve with no sense line once for every scale", () => {
    const { draw } = Valves.SIZED.solenoid_valve;
    const first = draw(PIPE, 1);
    // A resize drag sends a new scale on each step.
    for (let i = 1; i <= 50; i++) draw(PIPE, 1 + i / 50);
    expect(draw(PIPE, 1.37)).toBe(first);
  });

  it("should draw a regulator again for a new scale, as its sense line moves", () => {
    const { draw } = Valves.SIZED.regulator;
    expect(draw(PIPE, 2)).not.toBe(draw(PIPE, 1));
    expect(draw(PIPE, 2)).toBe(draw(PIPE, 2));
  });

  it("should keep only the newest drawings of a valve", () => {
    const { draw } = Valves.SIZED.regulator;
    const first = draw(PIPE, 1);
    for (let i = 1; i <= 50; i++) draw(PIPE, 1 + i / 50);
    expect(draw(PIPE, 1)).not.toBe(first);
  });
});
