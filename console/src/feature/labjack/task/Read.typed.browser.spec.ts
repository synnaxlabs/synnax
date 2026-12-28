// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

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

const client = createTestClient();

await preloadForms(LabJack.Task.FORMS);

const createDraft = async (device: string, channels: LabJack.Task.ReadChannel[]) =>
  await client.tasks.create(
    {
      name: `LabJack read task ${id.create()}`,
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

const deploy = async (device: string, channels: LabJack.Task.ReadChannel[]) => {
  const draft = await createDraft(device, channels);
  const { container, unmount } = await renderRead(draft.key);
  const task = await deployAndAwaitTask(
    client,
    container,
    draft.key,
    LabJack.Task.READ_SCHEMAS,
  );
  unmount();
  return task;
};

const failDeploy = async (device: string, channels: LabJack.Task.ReadChannel[]) => {
  const draft = await createDraft(device, channels);
  const { container, unmount } = await renderRead(draft.key);
  await clickFailedDeploy(container);
  return unmount;
};

const heldMessage = (name: string, device: string): RegExp =>
  new RegExp(`Channel ${name} already belongs to the device ${device}`);

describe("Read with typed devices", () => {
  it("should create no channel until the name of each port is free", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const taken = await client.channels.create({
      name: `${identifier}_AIN1`,
      dataType: "timestamp",
    });
    const channels = [createAnalogReadChannel("AIN0"), createAnalogReadChannel("AIN1")];
    const unmount = await failDeploy(key, channels);
    await screen.findByText(
      new RegExp(`Channel ${identifier}_AIN1 already exists with another data type`),
    );
    unmount();
    const name = `${identifier}_AIN0`;
    expect(await client.channels.retrieve({ where: { name: { eq: name } } })).toEqual(
      [],
    );
    await client.channels.delete(taken.key);
    const task = await deploy(key, channels);
    const ain0 = await client.channels.retrieve(task.config.channels[0].channel);
    expect(ain0.name).toBe(name);
  });

  it("should refuse a second device with the same identifier", async () => {
    const first = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key: first });
    const second = await createTypedLabJackDevice(client, { identifier });
    const { name } = await client.labjack.devices.retrieve({ key: first });
    await deploy(first, [createAnalogReadChannel("AIN0")]);
    const unmount = await failDeploy(second, [createAnalogReadChannel("AIN0")]);
    await screen.findByText(heldMessage(`${identifier}_AIN0`, name));
    unmount();
    const dev = await client.labjack.devices.retrieve({ key: second });
    expect(dev.ports.analogInput).toEqual({});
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
