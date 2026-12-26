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

import { LabJack } from "@/feature/labjack";
import {
  createAnalogReadChannel,
  createDigitalReadChannel,
  createDigitalWriteChannel,
  createLabJackDevice,
  createThermocoupleReadChannel,
} from "@/feature/labjack/testutil";

const client = createTestClient();

const deploy = async (
  type: string,
  model: LabJack.Device.Model,
  config: Record<string, unknown>,
): Promise<boolean> => {
  const { key: device } = await createLabJackDevice(client, { model });
  const { key } = await client.tasks.create({
    name: uniqueName("deploy"),
    type,
    config: { ...config, device },
  });
  const form = await LabJack.Task.FORMS[type].load();
  return await form.deploy({ client, key, signal: new AbortController().signal });
};

describe("deploy with the form closed", () => {
  it("should start a task whose client left fields to their defaults", async () => {
    expect(
      await deploy(LabJack.Task.READ_TYPE, LabJack.Device.T4_MODEL, {
        channels: [{ type: "analog", port: "AIN0" }],
      }),
    ).toBe(true);
  });

  it("should refuse a read task with two channels on one terminal", async () => {
    await expect(
      deploy(LabJack.Task.READ_TYPE, LabJack.Device.T4_MODEL, {
        channels: [createAnalogReadChannel("AIN4"), createDigitalReadChannel("DIO4")],
      }),
    ).rejects.toThrow("Another channel uses");
  });

  it("should refuse a T8 read task that samples a thermocouple too fast", async () => {
    await expect(
      deploy(LabJack.Task.READ_TYPE, LabJack.Device.T8_MODEL, {
        sampleRate: 300,
        streamRate: 25,
        channels: [createThermocoupleReadChannel("AIN0")],
      }),
    ).rejects.toThrow("A T8 task with thermocouples samples at 250 Hz or less");
  });

  it("should refuse a T7 read task on an address line of its Mux80", async () => {
    await expect(
      deploy(LabJack.Task.READ_TYPE, LabJack.Device.T7_MODEL, {
        channels: [createAnalogReadChannel("AIN48"), createDigitalReadChannel("DIO20")],
      }),
    ).rejects.toThrow("DIO20 addresses the Mux80 that AIN48 uses");
  });

  it("should refuse a write task with two channels on one port", async () => {
    await expect(
      deploy(LabJack.Task.WRITE_TYPE, LabJack.Device.T4_MODEL, {
        channels: [
          createDigitalWriteChannel("DIO4"),
          createDigitalWriteChannel("DIO4"),
        ],
      }),
    ).rejects.toThrow("Another channel uses");
  });
});
