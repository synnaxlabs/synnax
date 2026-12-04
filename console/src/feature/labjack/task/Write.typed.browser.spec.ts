// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { describe, expect, it, vi } from "vitest";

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

vi.mock("@/flags", async (importOriginal) => {
  const { FLAGS } = await importOriginal<{ FLAGS: object }>();
  return { FLAGS: { ...FLAGS, typedLabJackDevices: true } };
});

const client = createTestClient();

preloadForms(LabJack.Task.FORMS);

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

describe("Write with typed devices", () => {
  it("should keep a new state index when a later step of configure fails", async () => {
    const key = await createTypedLabJackDevice(client);
    const { identifier } = await client.labjack.devices.retrieve({ key });
    await client.channels.create({
      name: `${identifier}_DIO1_state`,
      dataType: "timestamp",
      isIndex: true,
    });
    const refused = await createWriteDraft(key, [createDigitalWriteChannel("DIO1")]);
    await failDeploy(LabJack.Task.WRITE_TYPE, refused.key);
    const { writeStateIndex } = await client.labjack.devices.retrieve({ key });
    expect(writeStateIndex).toBeDefined();

    const allowed = await createWriteDraft(key, [createDigitalWriteChannel("DIO0")]);
    await deploy(LabJack.Task.WRITE_TYPE, allowed.key);
    const after = await client.labjack.devices.retrieve({ key });
    expect(after.writeStateIndex).toBe(writeStateIndex);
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
    const copied = await createWriteDraft(second, [createDigitalWriteChannel("DIO0")]);
    await failDeploy(LabJack.Task.WRITE_TYPE, copied.key);
    const dev = await client.labjack.devices.retrieve({ key: second });
    expect(dev.writeStateIndex).toBeUndefined();
    expect(dev.ports.digitalOutput).toEqual({});
  });
});
