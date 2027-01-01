// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { logix, type Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Logix } from "@/feature/logix";
import {
  createBrowsedController,
  createController,
  createItem,
  expectTagError,
} from "@/feature/logix/testutil";
import { handleOf } from "@/platform/channel/testutil";
import {
  awaitEditableForm,
  clickFailedDeploy,
  deployAndAwaitTask,
  pickChannel,
  preloadForms,
  renderTaskFormTab,
  reportTaskStopped,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { dragOnto } from "@/testutil";

const client = createTestClient();

await preloadForms(Logix.Task.FORMS);

const createChannel = (
  tag: string,
  fields: Partial<Logix.Task.WriteChannel> = {},
): Logix.Task.WriteChannel =>
  logix.writeChannelZ.parse({ key: id.create(), tag, ...fields });

const createDraft = async (
  client: Synnax,
  device: logix.controller.Key,
  channels: Logix.Task.WriteChannel[],
) =>
  await client.tasks.create(
    {
      name: uniqueName("logix_write"),
      type: Logix.Task.WRITE_TYPE,
      config: Logix.Task.WRITE_SCHEMAS.config.parse({ device, channels }),
    },
    Logix.Task.WRITE_SCHEMAS,
  );

const renderWrite = async (taskKey: string) => {
  const rendered = await renderTaskFormTab(Logix.Task.FORMS[Logix.Task.WRITE_TYPE], {
    client,
    taskKey,
  });
  await awaitEditableForm();
  return rendered;
};

/** Deploys the task from its form, then closes the form. */
const deploy = async (taskKey: string) => {
  const { container, unmount } = await renderWrite(taskKey);
  const deployed = await deployAndAwaitTask(
    client,
    container,
    taskKey,
    Logix.Task.WRITE_SCHEMAS,
  );
  await reportTaskStopped(client, deployed.payload);
  unmount();
  return deployed;
};

describe("Logix write task form", () => {
  it("should create a command channel for each tag", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Setpoint");
    const draft = await createDraft(client, controller.key, [
      createChannel(tag),
      createChannel(`${tag}.Open`, { dataType: "boolean" }),
    ]);
    const { rack, config } = await deploy(draft.key);
    expect(rack).toBe(controller.rack);
    const keys = config.channels.map(({ cmdChannel }) => cmdChannel);
    const created = await Promise.all(
      keys.map(async (key) => await client.channels.retrieve(key)),
    );
    expect(created.map((c) => [c.handle, c.dataType.toString()])).toEqual([
      [handleOf(`${tag}_cmd`), "float32"],
      [handleOf(`${tag}_Open_cmd`), "boolean"],
    ]);
  });

  it("should command from the channel that the user picks", async () => {
    const picked = await client.channels.create({
      name: uniqueName("logix_pick"),
      dataType: "float32",
    });
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Setpoint")),
    ]);
    const { container } = await renderWrite(draft.key);
    await pickChannel(
      await screen.findByRole("button", { name: "Command channel" }),
      picked.handle,
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.WRITE_SCHEMAS,
    );
    expect(config.channels[0].cmdChannel).toBe(picked.key);
  });

  it("should change the data type of the command channel for a new data type", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Setpoint");
    const draft = await createDraft(client, controller.key, [createChannel(tag)]);
    const [before] = (await deploy(draft.key)).config.channels;
    const { container } = await renderWrite(draft.key);
    await screen.findByText(`${tag}_cmd`);
    await selectFromDropdown("float32", "int32");
    await waitFor(async () => {
      const { dataType } = await client.channels.retrieve(before.cmdChannel);
      expect(dataType.toString()).toBe("int32");
    });
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.WRITE_SCHEMAS,
    );
    expect(config.channels[0].cmdChannel).toBe(before.cmdChannel);
  });

  it("should add a command channel for a dropped tag", async () => {
    const { controller } = await createBrowsedController(client, {
      tags: [createItem("Program:Main.Rate", { type: "DINT", dataType: "int32" })],
    });
    const draft = await createDraft(client, controller.key, []);
    await renderWrite(draft.key);
    dragOnto(await screen.findByText("Main"), screen.getByText(/^No channels in task/));
    fireEvent.click(await screen.findByRole("button", { name: "Add" }));
    await screen.findByText("main_rate_cmd");
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Logix.Task.WRITE_SCHEMAS,
      });
      expect(config.channels).toMatchObject([
        { tag: "Program:Main.Rate", dataType: "int32", cmdChannel: 0 },
      ]);
    });
  });

  it("should not start with two writes of one tag", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Setpoint");
    const draft = await createDraft(client, controller.key, [
      createChannel(tag),
      createChannel(tag),
    ]);
    const { container } = await renderWrite(draft.key);
    await clickFailedDeploy(container);
    const [first, second] = screen.getAllByLabelText<HTMLInputElement>("Tag");
    await expectTagError(second, "Another channel writes the same tag");
    expect(first.getAttribute("aria-invalid")).not.toBe("true");
  });
});
