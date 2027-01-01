// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Flow } from "@/schematic/flow";
import { parseDrawing, sizedOf, specOf } from "@/schematic/testutil";

describe("Vacuum and cryogenics", () => {
  it.each([
    ["radiation_shield", 2],
    ["dilution_unit", 1],
  ] as const)(
    "should tint the adapters of %s as the tube they join",
    (name, adapters) => {
      const { draw } = sizedOf(name);
      const tinted = (tubes?: ReadonlyMap<string, number>): number =>
        parseDrawing(draw(tubes)).querySelectorAll(
          `[fill-opacity="${Flow.TINT.rest}"], [stroke-opacity="${Flow.TINT.rest}"]`,
        ).length;
      const wide = new Map(specOf(name).handles.map(({ key }) => [key, 20]));
      expect(tinted(wide) - tinted()).toBe(adapters);
    },
  );
});
