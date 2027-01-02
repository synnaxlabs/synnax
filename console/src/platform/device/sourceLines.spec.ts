// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, resource, task } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Device } from "@/platform/device";

const T7: resource.ID = { type: "labjack_device", key: "t7" };
const T4: resource.ID = { type: "labjack_device", key: "t4" };

const usedBy = (
  task: string,
  address: string,
  { device = T7, direction = "write" }: Partial<channel.Point & channel.Use> = {},
): channel.Use => ({
  id: { type: "task", key: task },
  direction,
  points: [{ device, address, names: [], disabled: false }],
});

const ch = (key: channel.Key, name: string, ...uses: channel.Use[]) => ({
  key,
  name,
  handle: `ch_${key}`,
  uses,
});

const port = (
  address: string,
  { free = true, ...rest }: Partial<Device.DeviceAddress> = {},
): Device.DeviceAddress => ({
  address,
  terminal: address,
  kind: address.replace(/\d+$/, ""),
  free,
  ...rest,
});

const line = (address: string) => ({
  key: address,
  address,
  kind: address.replace(/\d+$/, ""),
});

describe("sourceLines", () => {
  describe("sourceLinesOf", () => {
    it("should put a command and its state on one line", () => {
      const lines = Device.sourceLinesOf([
        ch(1, "valve_cmd", usedBy("w", "DIO4", { direction: "read" })),
        ch(2, "valve_state", usedBy("w", "DIO4")),
      ]);
      expect(lines).toHaveLength(1);
      expect(Device.nameOfLine(lines[0])).toBe("valve_cmd, valve_state");
    });

    it("should put the command first, in any order of the channels", () => {
      const [first] = Device.sourceLinesOf([
        ch(2, "ox_open", usedBy("w", "DIO4")),
        ch(1, "ox_valve", usedBy("w", "DIO4", { direction: "read" })),
      ]);
      expect(Device.nameOfLine(first)).toBe("ox_valve, ox_open");
    });

    it("should show the handle of a channel with no name", () => {
      const lines = Device.sourceLinesOf([ch(1, "", usedBy("a", "AIN0"))]);
      expect(lines[0].channels).toEqual([{ key: 1, name: "ch_1" }]);
    });

    it("should name a channel once that a task reads and writes", () => {
      const [first] = Device.sourceLinesOf([
        ch(1, "valve", usedBy("w", "DIO4"), usedBy("w", "DIO4", { direction: "read" })),
      ]);
      expect(first.channels).toEqual([{ key: 1, name: "valve" }]);
    });

    it("should give a channel a line for each of its addresses", () => {
      const lines = Device.sourceLinesOf([
        ch(1, "pt", usedBy("a", "AIN10"), usedBy("b", "AIN2", { device: T4 })),
        ch(2, "tc", usedBy("a", "AIN9")),
      ]);
      expect(lines.map(({ device, address }) => [device.key, address])).toEqual([
        ["t4", "AIN2"],
        ["t7", "AIN9"],
        ["t7", "AIN10"],
      ]);
    });

    it("should leave out records and tasks that name no address", () => {
      const plot = {
        ...usedBy("p", "AIN0"),
        id: { type: "lineplot", key: "p" },
      } as const;
      expect(
        Device.sourceLinesOf([ch(1, "pt", plot, usedBy("a", "")), ch(2, "plain")]),
      ).toEqual([]);
    });
  });

  describe("wordFor", () => {
    const [output] = Device.sourceLinesOf([
      ch(1, "valve_cmd", usedBy("w", "DIO4", { direction: "read" })),
      ch(2, "valve_state", usedBy("w", "DIO4")),
    ]);
    const [state] = Device.sourceLinesOf([ch(2, "valve_state", usedBy("w", "DIO4"))]);

    it("should call the place of a command an output", () => {
      expect(Device.wordFor([output])).toBe("output");
    });

    it("should call every other place a source, also beside an output", () => {
      expect(Device.wordFor([state])).toBe("source");
      expect(Device.wordFor([output, state])).toBe("source");
    });
  });

  describe("placeLines", () => {
    it("should keep the same port when it is free", () => {
      const placed = Device.placeLines([line("AIN3")], [port("AIN0"), port("AIN3")]);
      expect(placed.get("AIN3")).toBe("AIN3");
    });

    it("should pick the next free port when the same one is taken", () => {
      const placed = Device.placeLines(
        [line("AIN0")],
        [port("AIN0", { free: false }), port("AIN1", { free: false }), port("AIN2")],
      );
      expect(placed.get("AIN0")).toBe("AIN2");
    });

    it("should not give away a port that a later line keeps", () => {
      const placed = Device.placeLines(
        [line("AIN9"), line("AIN0")],
        [port("AIN0"), port("AIN1")],
      );
      expect([...placed]).toEqual([
        ["AIN0", "AIN0"],
        ["AIN9", "AIN1"],
      ]);
    });

    it("should pick only ports of the kind", () => {
      const placed = Device.placeLines([line("DAC5")], [port("AIN0"), port("DAC1")]);
      expect(placed.get("DAC5")).toBe("DAC1");
    });

    it("should use a terminal once when two kinds share it", () => {
      const placed = Device.placeLines(
        [line("AIN4"), line("DIO9")],
        [
          port("AIN4", { terminal: "FIO4" }),
          port("DIO4", { terminal: "FIO4" }),
          port("DIO5", { terminal: "FIO5" }),
        ],
      );
      expect(placed.get("DIO9")).toBe("DIO5");
    });

    it("should leave a line out when no port is left, or only one on a connector", () => {
      const placed = Device.placeLines(
        [line("AIN0"), line("AIN1")],
        [port("AIN5"), port("AIN48", { connector: "Mux80 X3" })],
      );
      expect([...placed]).toEqual([["AIN0", "AIN5"]]);
    });
  });

  describe("describeChanges", () => {
    const at = (task: string, address: string, device = T7): task.Place => ({
      device,
      deviceName: `DAQ ${device.key}`,
      address,
      task,
      taskName: `Task ${task}`,
    });
    const NONE: task.SourceChanges = {
      moved: [],
      created: [],
      emptied: [],
      allOff: [],
      adjusted: [],
      clearedTares: [],
      needs: [],
      stop: [],
      deploy: [],
    };
    const lines = Device.sourceLinesOf([ch(1, "pt", usedBy("a", "AIN0"))]);
    const describeChanges = (
      changes: Partial<task.SourceChanges>,
      pickedKeys: number[] = [1],
    ) =>
      Device.describeChanges({
        changes: { ...NONE, ...changes },
        lines,
        picked: new Set(pickedKeys),
        nameAt: ({ address }) => (address === "AIN1" ? "tc" : undefined),
        labelAt: ({ address }) => address.replace("DIO", "FIO"),
      });
    const picked = { channels: [1], from: at("a", "AIN0"), to: at("a", "AIN1") };

    it("should name the channel that reads another way, and count several", () => {
      const adjusted = [
        { channels: [1], note: "up to 10 V, not 11 V" },
        { channels: [1, 2], note: "coarser readings (12-bit)" },
      ];
      expect(describeChanges({ adjusted })).toEqual([
        "pt: up to 10 V, not 11 V.",
        "2 channels: coarser readings (12-bit).",
      ]);
    });

    it("should say nothing about the move that the person picked", () => {
      expect(describeChanges({ moved: [picked] })).toEqual([]);
    });

    it("should name the channel of a swap and its new port", () => {
      const swap = { channels: [2], from: at("a", "AIN1"), to: at("a", "AIN0") };
      expect(describeChanges({ moved: [picked, swap] })).toEqual(["tc goes to AIN0."]);
    });

    it("should name a channel of the dialog that another one moves", () => {
      const swap = { channels: [1], from: at("a", "AIN1"), to: at("a", "AIN0") };
      const moved = [{ ...picked, channels: [2] }, swap];
      expect(describeChanges({ moved }, [2])).toEqual(["tc goes to AIN0."]);
    });

    it("should name the device when a swap crosses devices", () => {
      const to = at("b", "AIN1", T4);
      const back = { channels: [2], from: to, to: at("a", "AIN0") };
      expect(describeChanges({ moved: [{ ...picked, to }, back] })).toEqual([
        "tc goes to AIN0 on DAQ t7.",
        "Adds to the task Task b.",
      ]);
    });

    it("should call a port what a person calls it", () => {
      const swap = { channels: [2], from: at("a", "DIO5"), to: at("a", "DIO4") };
      expect(describeChanges({ moved: [picked, swap] })).toEqual([
        "The channel on FIO5 goes to FIO4.",
      ]);
    });

    it("should speak of a command and its state as two channels", () => {
      const swap = { channels: [2, 3], from: at("a", "DIO5"), to: at("a", "DIO4") };
      expect(describeChanges({ moved: [picked, swap] })).toEqual([
        "The channels on FIO5 go to FIO4.",
      ]);
    });

    it("should leave out a device that the user cannot see", () => {
      const to = at("b", "AIN1", T4);
      const back = {
        channels: [2],
        from: to,
        to: { ...at("a", "AIN0"), deviceName: "" },
      };
      expect(describeChanges({ moved: [{ ...picked, to }, back] })).toEqual([
        "tc goes to AIN0.",
        "Adds to the task Task b.",
      ]);
    });

    it("should count the channels of many swaps", () => {
      const swaps = [2, 3, 4, 5].map((c) => ({
        channels: [c],
        from: at("a", `AIN${c}`),
        to: at("a", `AIN${c + 10}`),
      }));
      expect(describeChanges({ moved: [picked, ...swaps] })).toEqual([
        "4 other channels swap with these.",
      ]);
    });

    it("should name a task that it creates and one that it empties", () => {
      const to = at("b", "AIN0", T4);
      expect(
        describeChanges({
          moved: [{ ...picked, to }],
          created: ["b"],
          emptied: ["a"],
        }),
      ).toEqual(["Creates the task Task b.", "Task a has no channels left."]);
    });

    it("should name the task that the channels join", () => {
      const moved = [{ ...picked, to: at("b", "AIN0", T4) }];
      expect(describeChanges({ moved })).toEqual(["Adds to the task Task b."]);
    });

    it("should ask for a check of a channel that still uses a port, and say that a tare goes", () => {
      expect(
        describeChanges({
          moved: [picked],
          needs: [{ channel: 1, address: "AIN14" }],
          clearedTares: [1],
        }),
      ).toEqual(["Check pt, which still uses AIN14.", "Clears the tare of pt."]);
    });

    it("should name a channel that a swap moves when it loses something", () => {
      const swap = { channels: [2], from: at("a", "AIN1"), to: at("a", "AIN0") };
      expect(
        describeChanges({
          moved: [picked, swap],
          adjusted: [{ channels: [2], note: "0 to 2.5 V only" }],
          clearedTares: [1, 2],
        }),
      ).toEqual([
        "tc goes to AIN0.",
        "tc: 0 to 2.5 V only.",
        "Clears the tare of pt, tc.",
      ]);
    });

    it("should count the channels when many lose their tare", () => {
      expect(describeChanges({ clearedTares: [1, 2, 3, 4] })).toEqual([
        "Clears the tare of 4 channels.",
      ]);
    });
  });
});
