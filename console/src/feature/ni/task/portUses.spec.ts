// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Task } from "@/feature/ni/task";

const KEY = uuid.create();

const VIEW = {
  key: KEY,
  rack: 1,
  name: "Chamber card",
  model: "PXIe-6343",
  location: "PXI1Slot2",
  identifier: undefined,
  hardware: ni.device.hardwareZ.parse({
    analogInputs: [{ port: 0 }, { port: 1 }],
    analogOutputs: [{ port: 0 }],
    counterInputs: [{ port: 0 }],
    digitalPorts: [
      { port: 0, lines: 8, input: true, output: true },
      { port: 1, lines: 2, input: true },
    ],
  }),
};

describe("portUses", () => {
  it.each([
    ["ai1", ["Analog input"]],
    ["ao0", ["Analog output"]],
    ["ctr0", ["Counter input"]],
    ["port0/line3", ["Digital input", "Digital output"]],
    ["port1/line1", ["Digital input"]],
    ["port1/line2", []],
  ])("should give the uses of %s", (port, expected) => {
    expect(Task.portUses(VIEW, port).map(({ label }) => label)).toEqual(expected);
  });

  it("should give a use to every port that the device lists", () => {
    const ports = Task.devicePorts(VIEW, []);
    assertDefined(ports);
    for (const { prefix, numbers } of ports.banks)
      for (const number of numbers)
        expect(Task.portUses(VIEW, `${prefix}${number}`)).not.toHaveLength(0);
  });

  it("should give no uses for a device whose ports are unknown", () => {
    expect(Task.portUses({ ...VIEW, hardware: undefined }, "ai0")).toEqual([]);
  });

  it("should put an entry on the port that copies the last one", () => {
    const [input] = Task.portUses(VIEW, "ai1");
    const added = input.createEntry({
      channels: [
        {
          key: "a",
          type: "ai_voltage",
          device: KEY,
          port: 0,
          channel: 1,
          terminalConfig: "RSE",
          range: { lower: -5, upper: 5 },
        },
      ],
    });
    expect(added?.entry).toMatchObject({
      type: "ai_voltage",
      device: KEY,
      port: 1,
      range: { lower: -5, upper: 5 },
      channel: 0,
    });
  });

  it("should copy no input without a port, such as the built-in sensor", () => {
    const [input] = Task.portUses(VIEW, "ai1");
    const sensor = { key: "b", type: "ai_temp_builtin", device: KEY, channel: 2 };
    const voltage = { key: "a", type: "ai_voltage", device: KEY, port: 0, channel: 1 };
    const both = input.createEntry({ channels: [voltage, sensor] });
    expect(both?.neighbor?.key).toBe("a");
    expect(both?.entry).toMatchObject({ type: "ai_voltage", port: 1 });
    const alone = input.createEntry({ channels: [sensor] });
    expect(alone?.neighbor).toBeUndefined();
    expect(alone?.entry).toMatchObject({ type: "ai_voltage", port: 1 });
  });

  it("should copy no function generator, which takes no command", () => {
    const [output] = Task.portUses(VIEW, "ao0");
    const added = output.createEntry({
      channels: [{ key: "a", type: "ao_func_gen", device: KEY, port: 1, frequency: 1 }],
    });
    expect(added?.neighbor).toBeUndefined();
    expect(added?.entry).toMatchObject({ type: "ao_voltage", port: 0, cmdChannel: 0 });
  });
});
