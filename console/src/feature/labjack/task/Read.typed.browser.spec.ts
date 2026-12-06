// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { LabJack } from "@/feature/labjack";
import {
  createAnalogReadChannel,
  createDigitalReadChannel,
  createTypedLabJackDevice,
} from "@/feature/labjack/testutil";
import {
  awaitEditableForm,
  clickDeploy,
  clickFailedDeploy,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedLabJackDevices: true } };
});

const client = createTestClient();

preloadForms(LabJack.Task.FORMS);

const createDraft = async (device: string, channels: LabJack.Task.ReadChannel[]) =>
  await client.tasks.create(
    {
      name: "LabJack read task",
      type: LabJack.Task.READ_TYPE,
      config: { ...LabJack.Task.READ_SCHEMAS.config.parse({}), device, channels },
    },
    LabJack.Task.READ_SCHEMAS,
  );

const renderRead = async (taskKey: string) => {
  const rendered = await renderTaskFormTab(LabJack.Task.FORMS[LabJack.Task.READ_TYPE], {
    client,
    taskKey,
  });
  await awaitEditableForm();
  return rendered;
};

describe("Read with typed devices", () => {
  it("should keep a new index when a later step of configure fails", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    await client.channels.create({
      name: `${identifier}_AIN1`,
      dataType: "timestamp",
      isIndex: true,
    });
    const refused = await createDraft(key, [createAnalogReadChannel("AIN1")]);
    const first = await renderRead(refused.key);
    await clickFailedDeploy(first.container);
    first.unmount();
    const { readIndex } = await client.labjack.devices.retrieve({ key });
    expect(readIndex).toBeDefined();

    const allowed = await createDraft(key, [createAnalogReadChannel("AIN0")]);
    const second = await renderRead(allowed.key);
    await deployAndAwaitTask(
      client,
      second.container,
      allowed.key,
      LabJack.Task.READ_SCHEMAS,
    );
    second.unmount();
    const after = await client.labjack.devices.retrieve({ key });
    expect(after.readIndex).toBe(readIndex);
  });

  it("should keep the Mux80 when a task that reads it adds an address line", async () => {
    const key = await createTypedLabJackDevice(client);
    const ain48 = createAnalogReadChannel("AIN48");
    const draft = await createDraft(key, [ain48]);
    const first = await renderRead(draft.key);
    await deployAndAwaitTask(
      client,
      first.container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    first.unmount();
    const before = await client.labjack.devices.retrieve({ key });

    const both = await createDraft(key, [ain48, createDigitalReadChannel("DIO21")]);
    const second = await renderRead(both.key);
    await clickDeploy(second.container);
    expect(
      await screen.findByText("DIO21 addresses the Mux80 that AIN48 uses"),
    ).toBeTruthy();
    second.unmount();
    const after = await client.labjack.devices.retrieve({ key });
    expect(after.ports).toEqual(before.ports);
  });
});
