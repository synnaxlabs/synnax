// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import {
  createHardware,
  createNIDevice,
  createTypedNIDevice,
} from "@/feature/ni/task/testutil";
import { createWithHook } from "@/platform/task/testutil";

const client = createTestClient();

// A module whose inputs and outputs are on separate ports, as on the NI 9375.
const createDIOModule = async (inputPort: number, outputPort: number, rack?: number) =>
  await createNIDevice(client, {
    rack,
    properties: {
      hardware: {
        ...createHardware(),
        digitalPorts: [
          { port: inputPort, lines: 16, input: true, output: false },
          { port: outputPort, lines: 16, input: false, output: true },
        ],
      },
    },
  });

const createOnRack = async (rack: number) =>
  await createWithHook(NI.Task.useCreateAnalogWrite, NI.Task.ANALOG_WRITE_SCHEMAS, {
    rackKey: rack,
  });

describe("NI.Task create", () => {
  describe("with no device given", () => {
    it("should start on the only configured NI device of the rack", async () => {
      const rack = await client.racks.create({ name: uniqueName("ni_rack") });
      const dev = await createTypedNIDevice(client, rack.key);
      const tsk = await createOnRack(rack.key);
      expect(tsk.config.channels[0].device).toBe(dev.key);
    });

    it("should leave the device empty when the rack has two NI devices", async () => {
      const rack = await client.racks.create({ name: uniqueName("ni_rack") });
      await createTypedNIDevice(client, rack.key);
      await createTypedNIDevice(client, rack.key);
      const tsk = await createOnRack(rack.key);
      expect(tsk.config.channels[0].device).toBeUndefined();
    });

    it("should leave the device empty when the only NI device is not configured", async () => {
      const rack = await client.racks.create({ name: uniqueName("ni_rack") });
      await createTypedNIDevice(client, rack.key, { identifier: undefined });
      const tsk = await createOnRack(rack.key);
      expect(tsk.config.channels[0].device).toBeUndefined();
    });
  });

  it("should keep the channels of the given analog read config", async () => {
    const config = NI.Task.analogReadConfigZ.parse({
      channels: [{ ...NI.Task.createAIChannel(), key: "kept" }],
    });
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogRead,
      NI.Task.ANALOG_READ_SCHEMAS,
      { config },
    );
    expect(tsk.config.channels.map(({ key }) => key)).toEqual(["kept"]);
  });

  it("should create an analog write task on the given device", async () => {
    const dev = await createNIDevice(client);
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogWrite,
      NI.Task.ANALOG_WRITE_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.channels[0].device).toBe(dev.key);
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should keep the channels of the given analog write config", async () => {
    const config = NI.Task.analogWriteConfigZ.parse({
      channels: [{ ...NI.Task.createAOChannel(), key: "kept" }],
    });
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogWrite,
      NI.Task.ANALOG_WRITE_SCHEMAS,
      { config },
    );
    expect(tsk.config.channels.map(({ key }) => key)).toEqual(["kept"]);
  });

  it("should keep the channels of the given counter read config", async () => {
    const config = NI.Task.counterReadConfigZ.parse({
      channels: [{ ...NI.Task.createCIChannel(), key: "kept" }],
    });
    const tsk = await createWithHook(
      NI.Task.useCreateCounterRead,
      NI.Task.COUNTER_READ_SCHEMAS,
      { config },
    );
    expect(tsk.config.channels.map(({ key }) => key)).toEqual(["kept"]);
  });

  it("should start a digital read task on an input line", async () => {
    const dev = await createDIOModule(1, 0);
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalRead,
      NI.Task.DIGITAL_READ_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.channels[0].device).toBe(dev.key);
    expect(tsk.config.channels.map(({ port, line }) => [port, line])).toEqual([[1, 0]]);
  });

  it("should keep the channels of the given digital read config", async () => {
    const config = NI.Task.digitalReadConfigZ.parse({
      channels: [{ ...NI.Task.createDIChannel(), key: "kept" }],
    });
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalRead,
      NI.Task.DIGITAL_READ_SCHEMAS,
      { config },
    );
    expect(tsk.config.channels.map(({ key }) => key)).toEqual(["kept"]);
  });

  it("should start a digital write task on an output line", async () => {
    const dev = await createDIOModule(0, 1);
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalWrite,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.channels[0].device).toBe(dev.key);
    expect(tsk.config.channels.map(({ port, line }) => [port, line])).toEqual([[1, 0]]);
  });

  it("should start a digital write task with one channel on each given device", async () => {
    const a = await createDIOModule(0, 1);
    // The Core takes a task only when its devices share a rack.
    const b = await createDIOModule(0, 2, a.rack);
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalWrite,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
      { deviceKeys: [a.key, b.key] },
    );
    expect(
      tsk.config.channels.map(({ device, port, line }) => [device, port, line]),
    ).toEqual([
      [a.key, 1, 0],
      [b.key, 2, 0],
    ]);
  });

  it("should keep the channels of the given digital write config", async () => {
    const config = NI.Task.digitalWriteConfigZ.parse({
      channels: [{ ...NI.Task.createDOChannel(), key: "kept" }],
    });
    const tsk = await createWithHook(
      NI.Task.useCreateDigitalWrite,
      NI.Task.DIGITAL_WRITE_SCHEMAS,
      { config },
    );
    expect(tsk.config.channels.map(({ key }) => key)).toEqual(["kept"]);
  });
});
