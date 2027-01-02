// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Task } from "@/feature/ni/task";
import { Device } from "@/platform/device";

const HARDWARE = ni.device.hardwareZ.parse({
  analogInputs: [
    { port: 0, negative: 4 },
    { port: 1, negative: 5 },
    { port: 4 },
    { port: 5 },
  ],
  analogOutputs: [{ port: 0 }, { port: 1 }],
  counterInputs: [{ port: 0 }],
  digitalPorts: [
    { port: 0, lines: 8, input: true, output: true },
    { port: 1, lines: 2, input: true },
  ],
});

const DEVICE = { key: uuid.create(), hardware: HARDWARE };

const configOf = (channels: object[], device = DEVICE.key) => ({
  channels: channels.map((c, i) => ({ key: `${i}`, device, ...c })),
});

const analogRead = (...channels: object[]) => ({
  type: Task.ANALOG_READ_TYPE,
  config: configOf(channels),
});

const portsOf = (...args: Parameters<typeof Task.devicePorts>): Device.Ports => {
  const ports = Task.devicePorts(...args);
  if (ports == null) throw new Error("the ports of the device are unknown");
  return ports;
};

describe("devicePorts", () => {
  it("should list every port of a device that no task uses", () => {
    expect(Device.freePorts(portsOf(DEVICE, []))).toEqual([
      { prefix: "ai", numbers: [0, 1, 4, 5] },
      { prefix: "ao", numbers: [0, 1] },
      { prefix: "ctr", numbers: [0] },
      { prefix: "port0/line", numbers: [0, 1, 2, 3, 4, 5, 6, 7] },
      { prefix: "port1/line", numbers: [0, 1] },
    ]);
  });

  it("should count the ports of every task type", () => {
    const ports = portsOf(DEVICE, [
      analogRead({ type: "ai_voltage", port: 0, terminalConfig: "RSE" }),
      {
        type: Task.ANALOG_WRITE_TYPE,
        config: configOf([{ type: "ao_voltage", port: 1 }]),
      },
      {
        type: Task.COUNTER_READ_TYPE,
        config: configOf([{ type: "ci_frequency", port: 0 }]),
      },
      {
        type: Task.DIGITAL_READ_TYPE,
        config: configOf([{ type: "digital_input", port: 1, line: 1 }]),
      },
      {
        type: Task.DIGITAL_WRITE_TYPE,
        config: configOf([{ type: "digital_output", port: 0, line: 3 }]),
      },
    ]);
    expect(ports.used).toEqual(
      new Set(["ai0", "ao1", "ctr0", "port1/line1", "port0/line3"]),
    );
    expect(Device.countPorts(ports)).toEqual({ used: 5, total: 17 });
  });

  it("should count both inputs of a differential pair", () => {
    const { used } = portsOf(DEVICE, [
      analogRead({ type: "ai_voltage", port: 1, terminalConfig: "Diff" }),
    ]);
    expect(used).toEqual(new Set(["ai1", "ai5"]));
  });

  it("should count the port of a thermocouple's reference temperature", () => {
    const { used } = portsOf(DEVICE, [
      analogRead({
        type: "ai_thermocouple",
        port: 1,
        terminalConfig: "RSE",
        cjc: { source: "chan", port: 4 },
      }),
    ]);
    expect(used).toEqual(new Set(["ai1", "ai4"]));
  });

  it("should count a line that a task reads and another writes once", () => {
    const line = { port: 0, line: 2 };
    const ports = portsOf(DEVICE, [
      {
        type: Task.DIGITAL_READ_TYPE,
        config: configOf([{ type: "digital_input", ...line }]),
      },
      {
        type: Task.DIGITAL_WRITE_TYPE,
        config: configOf([{ type: "digital_output", ...line }]),
      },
    ]);
    expect(Device.countPorts(ports).used).toBe(1);
  });

  it("should leave out the channels of a task on other devices", () => {
    const { used } = portsOf(DEVICE, [
      analogRead(
        { type: "ai_voltage", port: 0, terminalConfig: "RSE" },
        {
          type: "ai_voltage",
          port: 1,
          terminalConfig: "RSE",
          device: uuid.create(),
        },
      ),
    ]);
    expect(used).toEqual(new Set(["ai0"]));
  });

  it("should not answer for a device with no reported ports", () => {
    expect(Task.devicePorts({ key: DEVICE.key }, [])).toBeNull();
  });

  it("should not answer for a task of another type", () => {
    expect(Task.devicePorts(DEVICE, [{ type: "other", config: {} }])).toBeNull();
  });
});
