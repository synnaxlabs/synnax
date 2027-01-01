// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";

const svg = "<svg/>";

describe("Custom.createBuiltin", () => {
  it("should leave selection padding out of a custom copy", () => {
    const padding = { top: 2, bottom: 2, left: 0, right: 0 };
    const spec = Custom.createBuiltin({ svg, handles: [], padding });
    expect(Custom.paddingOf(spec)).toEqual(padding);
    expect({ ...spec }).toEqual(Custom.createBuiltin({ svg, handles: [] }));
  });

  it("should give a symbol with no family no states or clicks", () => {
    expect(Custom.createBuiltin({ svg, handles: [] })).toMatchObject({
      parts: [],
      states: [],
      commands: [],
      looks: [Custom.NODE_STROKE_LOOK],
      interactions: [],
    });
  });

  it("should give a family with no commands a state but no click", () => {
    const spec = Custom.createBuiltin({ svg, handles: [], family: "light" });
    expect(spec).toMatchObject({ commands: [], interactions: [] });
    expect(spec.states.map((s) => s.key)).toEqual(["active"]);
  });

  it("should give a family that clicks a next between its two commands", () => {
    const spec = Custom.createBuiltin({ svg, handles: [], family: "valve" });
    expect(spec.interactions).toEqual([
      { type: "next", key: "click", commands: ["deactivate", "activate"] },
    ]);
  });

  it("should keep the looks and interactions that the params set", () => {
    const spec = Custom.createBuiltin({
      svg,
      handles: [],
      family: "valve",
      looks: [],
      interactions: [],
    });
    expect(spec).toMatchObject({ looks: [], interactions: [] });
  });
});

describe("Custom.outlineOf", () => {
  const OUTLINE = { path: "M0 0h1", at: { x: 2, y: 3 }, selectors: [".body"] };

  it("should give the outline of a built-in, which a custom copy leaves out", () => {
    const spec = Custom.createBuiltin({ svg, handles: [], outline: OUTLINE });
    expect(Custom.outlineOf(spec)).toBe(OUTLINE);
    expect(Custom.outlineOf({ ...spec })).not.toBe(OUTLINE);
  });

  it("should fall back to the box of the drawing inside its padding", () => {
    const markup =
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 40 30"><path /></svg>';
    const padding = { left: 4, top: 2, right: 6, bottom: 8 };
    const spec = Custom.createBuiltin({ svg: markup, handles: [], padding });
    const outline = Custom.outlineOf(spec);
    expect(outline).toMatchObject({ at: { x: 4, y: 2 }, selectors: [] });
    expect(outline?.path).toMatch(/^M5 0h20a5 5 0 0 1 5 5v10/);
  });

  it("should give none for a drawing that does not parse", () => {
    const spec = Custom.createBuiltin({ svg: "<svg", handles: [] });
    expect(Custom.outlineOf(spec)).toBeNull();
  });
});

describe("Custom.showsReadoutByDefault", () => {
  it.each(["valve", "normallyOpenValve"] as const)(
    "should show the readout of a %s state",
    (family) => {
      expect(Custom.showsReadoutByDefault(Custom.createFamilyState(family))).toBe(true);
    },
  );

  it.each(["pump", "switch", "contact", "light"] as const)(
    "should hide the readout of a %s state",
    (family) => {
      expect(Custom.showsReadoutByDefault(Custom.createFamilyState(family))).toBe(
        false,
      );
    },
  );

  it("should show the readout of a rate", () => {
    expect(
      Custom.showsReadoutByDefault({
        type: "number",
        key: "rate",
        name: "Rate",
        bounds: { lower: 0, upper: 100 },
      }),
    ).toBe(true);
  });

  it("should hide the readout of a custom enumeration", () => {
    expect(
      Custom.showsReadoutByDefault({
        ...Custom.createFamilyState("valve"),
        enumeration: "6c1d9a2e-55c4-4a8e-9b0e-0f3f1ac1d0a1",
      }),
    ).toBe(false);
  });

  it("should hide the readout of a state with no enumeration", () => {
    expect(
      Custom.showsReadoutByDefault({
        ...Custom.createFamilyState("valve"),
        enumeration: undefined,
      }),
    ).toBe(false);
  });
});
