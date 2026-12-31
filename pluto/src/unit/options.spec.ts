// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { unit } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Unit } from "@/unit";

const symbols = (...sources: string[]): string[] =>
  Unit.options(sources).map(({ symbol }) => symbol);

describe("Unit.options", () => {
  it("should give only units that the source converts to", () => {
    const given = symbols("psi");
    expect(given).toContain("bar");
    expect(given.every((to) => unit.Conversion.between("psi", to) != null)).toBe(true);
  });

  it("should give every unit that the source converts to", () => {
    const converts = unit.UNITS.filter(
      ({ symbol }) => unit.Conversion.between("°F", symbol) != null,
    );
    expect(symbols("°F")).toEqual(converts.map(({ symbol }) => symbol));
  });

  it("should not mix a gauge pressure with one that does not say its zero", () => {
    expect(symbols("psi")).not.toContain("psig");
  });

  it("should give the units of the first source first", () => {
    const given = symbols("°C", "psi");
    expect(given).toEqual([...symbols("°C"), ...symbols("psi")]);
  });

  it("should give each unit once for two sources of one kind", () => {
    expect(symbols("psi", "bar")).toEqual(symbols("psi"));
  });

  it.each(["", "widgets"])("should give nothing for %j", (source) => {
    expect(symbols(source)).toEqual([]);
  });
});
