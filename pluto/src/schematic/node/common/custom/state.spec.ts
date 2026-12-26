// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";

describe("Custom.applies", () => {
  const fault: schematic.symbol.State = {
    type: "enumeration",
    key: "fault",
    name: "Fault",
    match: { type: "exact" },
    default: 2,
  };
  const states = new Map([[fault.key, fault]]);
  const onFault = (value: number): schematic.symbol.Look => ({
    key: "look",
    when: { type: "equals", state: fault.key, values: [value] },
  });

  it("should apply a look with no condition at every value", () => {
    expect(Custom.applies({ key: "look" }, new Map(), Custom.NO_READINGS)).toBe(true);
  });

  it("should apply a look on a state with no value at the default of the state", () => {
    const readings = new Map([["active", { value: 1 }]]);
    expect(Custom.applies(onFault(2), states, readings)).toBe(true);
    expect(Custom.applies(onFault(1), states, readings)).toBe(false);
  });

  it("should not apply a look on a state that the symbol lacks", () => {
    expect(
      Custom.applies(onFault(2), new Map(), new Map([["fault", { value: 2 }]])),
    ).toBe(false);
  });

  describe("driven valve", () => {
    const VALVE = "0fdb5bf9-8929-4839-84f4-5bc0cda63344";
    const NORMALLY_OPEN = "18dd0627-e014-4c38-9fc8-cd077bdf3888";
    const statesOf = (enumeration: string) =>
      new Map<string, schematic.symbol.State>([
        [
          "valve",
          {
            type: "enumeration",
            key: "valve",
            name: "Valve",
            enumeration,
            match: { type: "exact" },
            default: 0,
          },
        ],
      ]);
    const on = (value: number): schematic.symbol.Look => ({
      key: "look",
      when: { type: "equals", state: "valve", values: [value] },
    });
    const noData = new Map([["valve", { value: NaN }]]);

    it.each([
      ["a valve", VALVE, 0],
      ["a normally open valve", NORMALLY_OPEN, 1],
    ])(
      "should apply only the shut look of %s whose channel has no data",
      (_, enumeration, shut) => {
        const states = statesOf(enumeration);
        expect(Custom.applies(on(shut), states, noData)).toBe(true);
        expect(Custom.applies(on(1 - shut), states, noData)).toBe(false);
      },
    );

    it("should apply the default look of a valve state with no source", () => {
      const states = statesOf(NORMALLY_OPEN);
      expect(Custom.applies(on(0), states, Custom.NO_READINGS)).toBe(true);
      expect(Custom.applies(on(1), states, Custom.NO_READINGS)).toBe(false);
    });
  });
});
