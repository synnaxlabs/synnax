// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Task } from "@/feature/labjack/task";
import { Device } from "@/platform/device";

const T4 = {
  model: "t4",
} as const;
const T7 = {
  model: "t7",
} as const;

const read = (...channels: object[]) => ({
  type: Task.READ_TYPE,
  config: { channels: channels.map((c, i) => ({ key: `${i}`, ...c })) },
});

const write = (...channels: object[]) => ({
  type: Task.WRITE_TYPE,
  config: { channels: channels.map((c, i) => ({ key: `${i}`, ...c })) },
});

const portsOf = (...args: Parameters<typeof Task.devicePorts>): Device.Ports => {
  const ports = Task.devicePorts(...args);
  if (ports == null) throw new Error("the ports of the device are unknown");
  return ports;
};

const freeOf = (...args: Parameters<typeof Task.devicePorts>): string[] =>
  Device.freePorts(portsOf(...args)).flatMap(({ prefix, numbers }) =>
    numbers.map((n) => `${prefix}${n}`),
  );

/** The names of the ports on a prefix from one number to another. */
const span = (prefix: string, from: number, to: number): string[] =>
  Array.from({ length: to - from + 1 }, (_, i) => `${prefix}${from + i}`);

describe("devicePorts", () => {
  it("should list every port of a device that no task uses", () => {
    expect(freeOf(T7, [])).toEqual([
      ...span("AIN", 0, 13),
      ...span("DAC", 0, 1),
      ...span("FIO", 0, 7),
      ...span("EIO", 0, 7),
      ...span("CIO", 0, 3),
      ...span("MIO", 0, 2),
    ]);
    expect(Device.countPorts(portsOf(T7, []))).toEqual({ used: 0, total: 39 });
  });

  it("should count the ports of read and write tasks", () => {
    const ports = portsOf(T7, [
      read({ type: "analog", port: "AIN0" }, { type: "digital", port: "DIO1" }),
      write({ type: "analog", port: "DAC1" }, { type: "digital", port: "DIO8" }),
    ]);
    expect(Device.countPorts(ports)).toEqual({ used: 4, total: 39 });
    expect(ports.used).toEqual(new Set(["AIN0", "FIO1", "DAC1", "EIO0"]));
  });

  it("should count a terminal that two port types share once", () => {
    const tasks = [
      read({ type: "analog", port: "AIN4" }),
      write({ type: "digital", port: "DIO4" }),
    ];
    const ports = portsOf(T4, tasks);
    expect(Device.countPorts(ports)).toEqual({ used: 1, total: 22 });
    expect(freeOf(T4, tasks).filter((name) => name.startsWith("FIO"))).toEqual(
      span("FIO", 5, 7),
    );
  });

  it("should count the port that a differential input reads against", () => {
    const { used } = portsOf(T7, [read({ type: "analog", port: "AIN2", negChan: 3 })]);
    expect(used).toEqual(new Set(["AIN2", "AIN3"]));
  });

  it("should count the port of a thermocouple's reference temperature", () => {
    const thermocouple = { type: "thermocouple", port: "AIN2" };
    const free = freeOf(T7, [read({ ...thermocouple, cjcSource: "AIN5" })]);
    expect(free.filter((name) => name.startsWith("AIN"))).toEqual([
      ...span("AIN", 0, 1),
      ...span("AIN", 3, 4),
      ...span("AIN", 6, 13),
    ]);
    expect(
      Device.countPorts(
        portsOf(T7, [read({ ...thermocouple, cjcSource: Task.DEVICE_CJC_SOURCE })]),
      ).used,
    ).toBe(1);
  });

  it("should count an entry that has a port but no channel yet", () => {
    expect(portsOf(T7, [read({ type: "analog", port: "AIN9" })]).used).toContain(
      "AIN9",
    );
  });

  it("should count nothing for an entry with no port yet", () => {
    const ports = portsOf(T7, [read({ type: "analog", port: "" })]);
    expect(Device.countPorts(ports).used).toBe(0);
  });

  describe("with a Mux80", () => {
    it("should list only the connectors that a task uses", () => {
      const ports = portsOf(T7, [read({ type: "analog", port: "AIN48" })]);
      expect(ports.banks.flatMap(({ connector }) => connector ?? [])).toEqual([
        "Mux80 X3",
      ]);
      expect(Device.freePorts(ports)).toContainEqual({
        prefix: "AIN",
        numbers: Array.from({ length: 23 }, (_, i) => i + 49),
        connector: "Mux80 X3",
      });
    });
    it("should count its address lines", () => {
      const { used } = portsOf(T7, [read({ type: "analog", port: "AIN48" })]);
      expect(used).toEqual(new Set(["AIN48", "MIO0", "MIO1", "MIO2"]));
    });
  });

  it("should not answer for a task of another type", () => {
    expect(Task.devicePorts(T7, [{ type: "other", config: {} }])).toBeNull();
  });
});
