// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { ni } from "@/ni";

const KEY = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";

const createChassis = (): ni.chassis.Chassis =>
  ni.chassis.chassisZ.parse({
    key: KEY,
    rack: 1,
    name: "PXI1",
    resourceName: "PXI1Slot0",
    model: "PXIe-1083",
  });

describe("ni.chassis reduceAll", () => {
  it("should set the model and keep the name", () => {
    const { next } = ni.chassis.reduceAll(createChassis(), [
      ni.chassis.set({ path: ["model"], value: "Rev B" }),
    ]);
    expect(next.model).toBe("Rev B");
    expect(next.name).toBe("PXI1");
  });

  it("should decode a snake_case path into the camelCase field", () => {
    const { next } = ni.chassis.reduceAll(createChassis(), [
      ni.chassis.set({ path: ["resource_name"], value: "PXI2Slot0" }),
    ]);
    expect(next.resourceName).toBe("PXI2Slot0");
  });

  it("should return an inverse that restores the chassis", () => {
    const prev = createChassis();
    const { next, inverse } = ni.chassis.reduceAll(prev, [
      ni.chassis.set({ path: ["name"], value: "R" }),
    ]);
    expect(ni.chassis.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should throw for a set of the key", () => {
    expect(() =>
      ni.chassis.reduceAll(createChassis(), [
        ni.chassis.set({ path: ["key"], value: KEY }),
      ]),
    ).toThrow();
  });
});
