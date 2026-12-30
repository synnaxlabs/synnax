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
const CHASSIS = "0b6e2c4a-1d3f-4e5a-9b7c-8d6e5f4a3b2c";

const createDevice = (): ni.device.Device =>
  ni.device.deviceZ.parse({
    key: KEY,
    rack: 1,
    name: "Dev1",
    resourceName: "Mod1",
    model: "PXIe-4300",
    chassis: CHASSIS,
    hardware: { aiMinRate: 1 },
  });

describe("ni.device reduceAll", () => {
  it("should set the name and keep the other fields by identity", () => {
    const prev = createDevice();
    const { next } = ni.device.reduceAll(prev, [
      ni.device.set({ path: ["name"], value: "R" }),
    ]);
    expect(next.name).toBe("R");
    expect(next.hardware).toBe(prev.hardware);
  });

  it("should set the alias", () => {
    const { next } = ni.device.reduceAll(createDevice(), [
      ni.device.set({ path: ["alias"], value: "cDAQ1Mod1" }),
    ]);
    expect(next.alias).toBe("cDAQ1Mod1");
  });

  it("should remove the chassis for a null set", () => {
    const { next } = ni.device.reduceAll(createDevice(), [
      ni.device.set({ path: ["chassis"], value: null }),
    ]);
    expect(next.chassis).toBeUndefined();
  });

  it.each(["serial", "identifier"] as const)(
    "should remove the %s for a null set",
    (field) => {
      const { next } = ni.device.reduceAll(createDevice(), [
        ni.device.set({ path: [field], value: "dev1" }),
        ni.device.set({ path: [field], value: null }),
      ]);
      expect(next).not.toHaveProperty(field);
    },
  );

  it("should decode a nested snake_case path into the camelCase field", () => {
    const { next } = ni.device.reduceAll(createDevice(), [
      ni.device.set({ path: ["hardware", "ai_min_rate"], value: 42 }),
    ]);
    expect(next.hardware?.aiMinRate?.valueOf()).toBe(42);
  });

  it("should return an inverse that restores the device", () => {
    const prev = createDevice();
    const { next, inverse } = ni.device.reduceAll(prev, [
      ni.device.set({ path: ["identifier"], value: "dev1" }),
    ]);
    expect(ni.device.reduceAll(next, inverse).next).toEqual(prev);
  });

  it("should throw for a set of the key", () => {
    expect(() =>
      ni.device.reduceAll(createDevice(), [
        ni.device.set({ path: ["key"], value: CHASSIS }),
      ]),
    ).toThrow();
  });

  it("should throw for a set of the status", () => {
    expect(() =>
      ni.device.reduceAll(createDevice(), [
        ni.device.set({ path: ["status"], value: {} }),
      ]),
    ).toThrow();
  });
});
