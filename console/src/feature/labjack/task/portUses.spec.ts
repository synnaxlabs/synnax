// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { labjack } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Task } from "@/feature/labjack/task";

const KEY = uuid.create();

const usesOf = (model: labjack.device.Model, port: string) =>
  Task.portUses({ key: KEY, model }, port);

describe("portUses", () => {
  it.each([
    ["t7", "AIN3", [["Analog input", "AIN3"]]],
    ["t7", "DAC1", [["Analog output", "DAC1"]]],
    [
      "t7",
      "EIO0",
      [
        ["Digital input", "DIO8"],
        ["Digital output", "DIO8"],
      ],
    ],
    [
      "t4",
      "FIO4",
      [
        ["Analog input", "AIN4"],
        ["Digital input", "DIO4"],
        ["Digital output", "DIO4"],
      ],
    ],
    ["t4", "FIO40", []],
  ] as const)("should give the uses of a port on a %s: %s", (model, port, expected) => {
    expect(usesOf(model, port).map(({ label, address }) => [label, address])).toEqual(
      expected,
    );
  });

  it.each(["t4", "t7", "t8"] as const)(
    "should give a use to every port that a %s lists",
    (model) => {
      const ports = Task.devicePorts({ model }, []);
      assertDefined(ports);
      for (const { prefix, numbers } of ports.banks)
        for (const number of numbers)
          expect(usesOf(model, `${prefix}${number}`)).not.toHaveLength(0);
    },
  );

  it("should copy the last input of the kind that the port takes", () => {
    const [analog, digital] = usesOf("t4", "FIO4");
    const config = {
      device: KEY,
      channels: [
        { key: "a", type: "analog", port: "AIN0", range: 1 },
        { key: "b", type: "digital", port: "DIO5" },
      ],
    };
    const copied = analog.createEntry(config);
    expect(copied?.neighbor?.key).toBe("a");
    expect(copied?.entry).toMatchObject({ type: "analog", port: "AIN4", range: 1 });
    expect(copied?.entry.key).not.toBe("a");
    expect(digital.createEntry(config)?.entry).toMatchObject({
      type: "digital",
      port: "DIO4",
    });
  });

  it("should give no entry for a config that it cannot read", () => {
    expect(usesOf("t7", "AIN3")[0].createEntry({ channels: "none" })).toBeNull();
  });

  it("should offer only the channels of entries that fit the port", () => {
    const [input] = usesOf("t7", "AIN3");
    const config = {
      device: KEY,
      channels: [
        { key: "a", type: "analog", port: "AIN0", channel: 1 },
        { key: "b", type: "digital", port: "DIO5", channel: 2 },
      ],
    };
    expect(input.channelsOf(config)).toEqual([1]);
  });

  it("should offer the command of an output, not its state", () => {
    const [output] = usesOf("t7", "DAC1");
    const config = {
      device: KEY,
      channels: [
        { key: "a", type: "analog", port: "DAC0", cmdChannel: 1, stateChannel: 2 },
      ],
    };
    expect(output.channelsOf(config)).toEqual([1]);
  });
});
