// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { TimeStamp } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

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

const takenIndexMessage = (name: string): RegExp =>
  new RegExp(`A channel named ${name} already exists. Rename or delete it`);

describe("Read with typed devices", () => {
  it("should delete the new index when a channel name is taken", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    await client.channels.create({
      name: `${identifier}_AIN1`,
      dataType: "timestamp",
      isIndex: true,
    });
    // AIN0 is created on the new index before the taken name of AIN1 fails the deploy.
    const refused = await createDraft(key, [
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN1"),
    ]);
    const first = await renderRead(refused.key);
    await clickFailedDeploy(first.container);
    first.unmount();
    expect(await client.channels.retrieve({ name: [`${identifier}_time`] })).toEqual(
      [],
    );
    expect(await client.channels.retrieve({ name: [`${identifier}_AIN0`] })).toEqual(
      [],
    );

    const allowed = await createDraft(key, [createAnalogReadChannel("AIN0")]);
    const second = await renderRead(allowed.key);
    const task = await deployAndAwaitTask(
      client,
      second.container,
      allowed.key,
      LabJack.Task.READ_SCHEMAS,
    );
    second.unmount();
    const ain0 = await client.channels.retrieve(task.config.channels[0].channel);
    const index = await client.channels.retrieve(ain0.index);
    expect(index.name).toBe(`${identifier}_time`);
  });

  it("should give a new port the index after the index is renamed", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const first = await deploy(key, [createAnalogReadChannel("AIN0")]);
    const ain0 = await client.channels.retrieve(first.config.channels[0].channel);
    await client.channels.rename(ain0.index, `${identifier}_clock`);
    const second = await deploy(key, [
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN1"),
    ]);
    const ain1 = await client.channels.retrieve(second.config.channels[1].channel);
    expect(ain1.index).toBe(ain0.index);
    expect(await client.channels.retrieve({ name: [`${identifier}_time`] })).toEqual(
      [],
    );
  });

  it("should name the index when every channel on it is deleted", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const first = await deploy(key, [createAnalogReadChannel("AIN0")]);
    const ain0 = await client.channels.retrieve(first.config.channels[0].channel);
    await client.tasks.delete(first.key);
    await client.labjack.devices.dispatch(
      key,
      labjack.device.set({ path: ["ports", "analog_input"], value: {} }),
    );
    await client.write(TimeStamp.now(), { [ain0.index]: [TimeStamp.now()] });
    await client.channels.delete(ain0.key);
    const unmount = await failDeploy(key, [createAnalogReadChannel("AIN0")]);
    await screen.findByText(takenIndexMessage(`${identifier}_time`));
    unmount();
    const index = await client.channels.retrieve(ain0.index);
    expect(index.name).toBe(`${identifier}_time`);
  });

  it("should deploy after a lost connection left the new channels", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const error = new Error("the connection is lost");
    const lost = [
      vi.spyOn(client.labjack.devices, "dispatch").mockRejectedValueOnce(error),
      vi.spyOn(client.channels, "delete").mockRejectedValueOnce(error),
      // The failed cleanup logs its error.
      vi.spyOn(console, "error").mockImplementation(() => {}),
    ];
    onTestFinished(() => lost.forEach((spy) => spy.mockRestore()));
    const unmount = await failDeploy(key, [createAnalogReadChannel("AIN0")]);
    unmount();
    const left = await client.channels.retrieve(`${identifier}_time`);
    const task = await deploy(key, [createAnalogReadChannel("AIN0")]);
    const ain0 = await client.channels.retrieve(task.config.channels[0].channel);
    expect(ain0.index).toBe(left.key);
  });

  it("should refuse a second device with the same identifier", async () => {
    const first = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key: first });
    const second = await createTypedLabJackDevice(client, { identifier });
    const owned = await deploy(first, [createAnalogReadChannel("AIN0")]);
    const ain0 = await client.channels.retrieve(owned.config.channels[0].channel);
    const unmount = await failDeploy(second, [createAnalogReadChannel("AIN0")]);
    await screen.findByText(takenIndexMessage(`${identifier}_time`));
    unmount();
    const index = await client.channels.retrieve(ain0.index);
    expect(index.name).toBe(`${identifier}_time`);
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
