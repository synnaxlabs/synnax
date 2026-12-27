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
      name: `LabJack read task ${id.create()}`,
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
      name: `LabJack write task ${id.create()}`,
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

const heldMessage = (name: string, device: string): RegExp =>
  new RegExp(`Channel ${name} already belongs to the device ${device}`);

describe("Write with typed devices", () => {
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
    const { name } = await client.labjack.devices.retrieve({ key: first });
    const copied = await createWriteDraft(second, [createDigitalWriteChannel("DIO0")]);
    const { container, unmount } = await render(LabJack.Task.WRITE_TYPE, copied.key);
    await clickFailedDeploy(container);
    await screen.findByText(heldMessage(`${identifier}_DIO0_state`, name));
    unmount();
    const dev = await client.labjack.devices.retrieve({ key: second });
    expect(dev.ports.digitalOutput).toEqual({});
  });
});
