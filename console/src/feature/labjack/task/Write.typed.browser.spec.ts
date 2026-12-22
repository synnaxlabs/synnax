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
  createDigitalWriteChannel,
  createTypedLabJackDevice,
} from "@/feature/labjack/testutil";
import {
  awaitEditableForm,
  clickFailedDeploy,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

const client = createTestClient();

await preloadForms(LabJack.Task.FORMS);

const createReadDraft = async (device: string, channels: LabJack.Task.ReadChannel[]) =>
  await client.tasks.create(
    {
      name: "LabJack read task",
      type: LabJack.Task.READ_TYPE,
      config: { ...LabJack.Task.READ_SCHEMAS.config.parse({}), device, channels },
    },
    LabJack.Task.READ_SCHEMAS,
  );

const createWriteDraft = async (
  device: string,
  channels: LabJack.Task.WriteChannel[],
) =>
  await client.tasks.create(
    {
      name: "LabJack write task",
      type: LabJack.Task.WRITE_TYPE,
      config: { ...LabJack.Task.WRITE_SCHEMAS.config.parse({}), device, channels },
    },
    LabJack.Task.WRITE_SCHEMAS,
  );

const render = async (type: string, taskKey: string) => {
  const rendered = await renderTaskFormTab(LabJack.Task.FORMS[type], {
    client,
    taskKey,
  });
  await awaitEditableForm();
  return rendered;
};

const deploy = async (type: string, taskKey: string): Promise<void> => {
  const { container, unmount } = await render(type, taskKey);
  await deployAndAwaitTask(client, container, taskKey);
  unmount();
};

const failDeploy = async (type: string, taskKey: string): Promise<void> => {
  const { container, unmount } = await render(type, taskKey);
  await clickFailedDeploy(container);
  unmount();
};

const takenIndexMessage = (name: string): RegExp =>
  new RegExp(`A channel named ${name} already exists. Rename or delete it`);

const deployWrite = async (device: string, channels: LabJack.Task.WriteChannel[]) => {
  const draft = await createWriteDraft(device, channels);
  await deploy(LabJack.Task.WRITE_TYPE, draft.key);
  const { ports } = await client.labjack.devices.retrieve({ key: device });
  return ports;
};

const stateOf = async (device: string): Promise<number> => {
  const { ports } = await client.labjack.devices.retrieve({ key: device });
  const [output] = Object.values(ports.digitalOutput);
  return output?.state ?? 0;
};

describe("Write with typed devices", () => {
  it("should delete the new state index when a channel name is taken", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const indexName = `${identifier}_write_state_time`;
    await client.channels.create({
      name: `${identifier}_DIO1_state`,
      dataType: "timestamp",
      isIndex: true,
    });
    // The state of DIO0 is created on the new index before the taken name of DIO1
    // fails the deploy.
    const refused = await createWriteDraft(key, [
      createDigitalWriteChannel("DIO0"),
      createDigitalWriteChannel("DIO1"),
    ]);
    await failDeploy(LabJack.Task.WRITE_TYPE, refused.key);
    expect(await client.channels.retrieve({ name: [indexName] })).toEqual([]);
    expect(
      await client.channels.retrieve({ name: [`${identifier}_DIO0_state`] }),
    ).toEqual([]);

    const allowed = await createWriteDraft(key, [createDigitalWriteChannel("DIO0")]);
    await deploy(LabJack.Task.WRITE_TYPE, allowed.key);
    const { ports } = await client.labjack.devices.retrieve({ key });
    expect(Object.keys(ports.digitalOutput)).toEqual(["DIO0"]);
    const [output] = Object.values(ports.digitalOutput);
    const state = await client.channels.retrieve(output?.state ?? 0);
    const index = await client.channels.retrieve(state.index);
    expect(index.name).toBe(indexName);
  });

  it("should detach the Mux80 when a write task maps an address line", async () => {
    const key = await createTypedLabJackDevice(client);
    const read = await createReadDraft(key, [createAnalogReadChannel("AIN48")]);
    await deploy(LabJack.Task.READ_TYPE, read.key);
    const write = await createWriteDraft(key, [createDigitalWriteChannel("DIO21")]);
    await deploy(LabJack.Task.WRITE_TYPE, write.key);
    const { ports } = await client.labjack.devices.retrieve({ key });
    expect(ports).toMatchObject({ mux80Attached: false, analogInput: {} });
    expect(Object.keys(ports.digitalOutput)).toEqual(["DIO21"]);
  });

  it("should refuse the channels of another device with the same identifier", async () => {
    const first = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key: first });
    const second = await createTypedLabJackDevice(client, { identifier });
    const owned = await createWriteDraft(first, [createDigitalWriteChannel("DIO0")]);
    await deploy(LabJack.Task.WRITE_TYPE, owned.key);
    const index = (await client.channels.retrieve(await stateOf(first))).index;
    const copied = await createWriteDraft(second, [createDigitalWriteChannel("DIO0")]);
    const { container, unmount } = await render(LabJack.Task.WRITE_TYPE, copied.key);
    await clickFailedDeploy(container);
    await screen.findByText(takenIndexMessage(`${identifier}_write_state_time`));
    unmount();
    const dev = await client.labjack.devices.retrieve({ key: second });
    expect(dev.ports.digitalOutput).toEqual({});
    expect((await client.channels.retrieve(index)).name).toBe(
      `${identifier}_write_state_time`,
    );
  });

  it("should deploy after a lost connection left the new channels", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const draft = await createWriteDraft(key, [createDigitalWriteChannel("DIO0")]);
    const error = new Error("the connection is lost");
    const lost = [
      vi.spyOn(client.labjack.devices, "dispatch").mockRejectedValueOnce(error),
      vi.spyOn(client.channels, "delete").mockRejectedValueOnce(error),
      // The failed cleanup logs its error.
      vi.spyOn(console, "error").mockImplementation(() => {}),
    ];
    onTestFinished(() => lost.forEach((spy) => spy.mockRestore()));
    await failDeploy(LabJack.Task.WRITE_TYPE, draft.key);
    const left = await client.channels.retrieve(`${identifier}_write_state_time`);
    await deploy(LabJack.Task.WRITE_TYPE, draft.key);
    const state = await client.channels.retrieve(await stateOf(key));
    expect(state.index).toBe(left.key);
  });

  it("should give a new state the index after the index is renamed", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    await deployWrite(key, [createDigitalWriteChannel("DIO0")]);
    const dio0 = await client.channels.retrieve(await stateOf(key));
    await client.channels.rename(dio0.index, `${identifier}_write_clock`);
    const ports = await deployWrite(key, [
      createDigitalWriteChannel("DIO0"),
      createDigitalWriteChannel("DIO1"),
    ]);
    const dio1 = Object.entries(ports.digitalOutput).find(([port]) => port === "DIO1");
    const state = await client.channels.retrieve(dio1?.[1]?.state ?? 0);
    expect(state.index).toBe(dio0.index);
    expect(
      await client.channels.retrieve({ name: [`${identifier}_write_state_time`] }),
    ).toEqual([]);
  });

  it("should name the state index when every state on it is deleted", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    const owned = await createWriteDraft(key, [createDigitalWriteChannel("DIO0")]);
    await deploy(LabJack.Task.WRITE_TYPE, owned.key);
    const dio0 = await client.channels.retrieve(await stateOf(key));
    await client.tasks.delete(owned.key);
    await client.labjack.devices.dispatch(
      key,
      labjack.device.set({ path: ["ports", "digital_output"], value: {} }),
    );
    await client.write(TimeStamp.now(), { [dio0.index]: [TimeStamp.now()] });
    await client.channels.delete(dio0.key);
    const draft = await createWriteDraft(key, [createDigitalWriteChannel("DIO0")]);
    const { container, unmount } = await render(LabJack.Task.WRITE_TYPE, draft.key);
    await clickFailedDeploy(container);
    await screen.findByText(takenIndexMessage(`${identifier}_write_state_time`));
    unmount();
    expect((await client.channels.retrieve(dio0.index)).name).toBe(
      `${identifier}_write_state_time`,
    );
  });
});
