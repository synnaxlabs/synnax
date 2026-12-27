// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { scale } from "@/scale";

const KEY = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";
const PROJECT = "7c9f5a3e-4b6d-4e8f-8ab1-2c3d4e5f6071";
const DUE = new TimeStamp("2027-03-03T00:00:00Z");

const createPT104 = (): scale.Scale =>
  scale.scaleZ.parse({
    key: KEY,
    name: "PT-104",
    inputUnit: "V",
    outputUnit: "psi",
    curve: {
      type: "map",
      preScaled: { lower: 0.5, upper: 4.5 },
      scaled: { lower: 0, upper: 500 },
    },
    serialNumber: "88213",
  });

describe("scale.reduceAll", () => {
  it("should set the output unit and keep the curve by identity", () => {
    const prev = createPT104();
    const { next } = scale.reduceAll(prev, [
      scale.set({ path: ["outputUnit"], value: "bar" }),
    ]);
    expect(next.outputUnit).toBe("bar");
    expect(next.curve).toBe(prev.curve);
  });

  it("should replace the curve with another kind", () => {
    const curve = { type: "linear", slope: 125, offset: -62.5 };
    const { next } = scale.reduceAll(createPT104(), [
      scale.set({ path: ["curve"], value: curve }),
    ]);
    expect(next.curve).toEqual(curve);
  });

  it("should set one number of the curve", () => {
    const { next, targets } = scale.reduceAll(createPT104(), [
      scale.set({ path: ["curve", "scaled", "upper"], value: 450 }),
    ]);
    expect(next.curve).toMatchObject({ scaled: { lower: 0, upper: 450 } });
    expect(targets).toEqual(["curve.scaled.upper"]);
  });

  it.each([
    [
      "a map with two equal readings",
      {
        type: "map",
        preScaled: { lower: 4.5, upper: 4.5 },
        scaled: { lower: 0, upper: 500 },
      },
    ],
    [
      "a table out of order",
      {
        type: "table",
        breakpoints: [
          { preScaled: 1, scaled: 20 },
          { preScaled: 0, scaled: 0 },
        ],
      },
    ],
    ["a polynomial with no coefficients", { type: "polynomial", coeffs: [] }],
  ])("should hold %s, which only the Core refuses", (_, curve) => {
    const { next } = scale.reduceAll(createPT104(), [
      scale.set({ path: ["curve"], value: curve }),
    ]);
    expect(next.curve).toEqual(curve);
  });

  it("should throw for a curve of an unknown kind", () => {
    expect(() =>
      scale.reduceAll(createPT104(), [
        scale.set({ path: ["curve"], value: { type: "spline" } }),
      ]),
    ).toThrow("Failed to parse curve");
  });

  it("should set and remove the due date", () => {
    const { next } = scale.reduceAll(createPT104(), [
      scale.set({ path: ["due"], value: DUE }),
    ]);
    expect(next.due).toEqual(DUE);
    const cleared = scale.reduceAll(next, [scale.remove({ path: [], key: "due" })]);
    expect(cleared.next.due).toBeUndefined();
  });

  it("should set the project", () => {
    const { next } = scale.reduceAll(createPT104(), [
      scale.set({ path: ["project"], value: PROJECT }),
    ]);
    expect(next.project).toBe(PROJECT);
  });

  it("should return an inverse that restores the scale", () => {
    const prev = createPT104();
    const { inverse, next } = scale.reduceAll(prev, [
      scale.set({ path: ["serialNumber"], value: "90001" }),
    ]);
    expect(scale.reduceAll(next, inverse).next).toEqual(prev);
  });

  it.each(["key", "uses"])("should throw for a set of the %s", (field) => {
    expect(() =>
      scale.reduceAll(createPT104(), [scale.set({ path: [field], value: KEY })]),
    ).toThrow(`no editable field at "${field}"`);
  });

  it("should replace the scale with a created one", () => {
    const created = { ...createPT104(), name: "Created" };
    const { next, inverse } = scale.reduceAll(createPT104(), [
      scale.create({ scale: created }),
    ]);
    expect(next).toEqual(created);
    expect(inverse).toEqual([]);
  });
});

describe("scale.encode", () => {
  it("should write a path in the snake case that the Core stores", () => {
    expect(
      scale.encode(
        createPT104(),
        scale.set({ path: ["curve", "preScaled", "upper"], value: 5 }),
      ),
    ).toEqual(scale.set({ path: ["curve", "pre_scaled", "upper"], value: 5 }));
  });

  it("should write a curve in snake case", () => {
    expect(
      scale.encode(
        createPT104(),
        scale.set({
          path: ["curve"],
          value: {
            type: "table",
            breakpoints: [
              { preScaled: 0, scaled: 0 },
              { preScaled: 1, scaled: 20 },
            ],
          },
        }),
      ),
    ).toEqual(
      scale.set({
        path: ["curve"],
        value: {
          type: "table",
          breakpoints: [
            { pre_scaled: 0, scaled: 0 },
            { pre_scaled: 1, scaled: 20 },
          ],
        },
      }),
    );
  });
});
