// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  logix,
  panel,
  project,
  rack,
  status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { createElement, Fragment } from "react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Logix } from "@/feature/logix";
import {
  createBrowsedController,
  createController,
  createItem,
  createStructure,
  expectTagError,
} from "@/feature/logix/testutil";
import { handleOf } from "@/platform/channel/testutil";
import {
  createScale,
  expectRawChannel,
  pickNoScale,
  pickScale,
  saveRawReading,
} from "@/platform/scale/testutil";
import type { Task } from "@/platform/task";
import {
  awaitEditableForm,
  awaitTare,
  clickFailedDeploy,
  commitFieldInput,
  createTaskReadOnlyClient,
  deployAndAwaitTask,
  expectRedeployTooltip,
  pickChannel,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
  reportTaskStopped,
  selectFromDropdown,
} from "@/platform/task/testutil";
import {
  dragOnto,
  findDialogTriggerByText,
  findIconButton,
  isPlutoDisabled,
} from "@/testutil";

const client = createTestClient();

await preloadForms(Logix.Task.FORMS);

const createChannel = (
  tag: string,
  fields: Partial<Logix.Task.ReadChannel> = {},
): Logix.Task.ReadChannel =>
  logix.readChannelZ.parse({ key: id.create(), tag, ...fields });

const createDraft = async (
  client: Synnax,
  device: logix.controller.Key | undefined,
  channels: Logix.Task.ReadChannel[],
) =>
  await client.tasks.create(
    {
      name: uniqueName("logix_read"),
      type: Logix.Task.READ_TYPE,
      config: Logix.Task.READ_SCHEMAS.config.parse({ device, channels }),
    },
    Logix.Task.READ_SCHEMAS,
  );

const renderRead = async (taskKey: string, as: Synnax = client) => {
  const rendered = await renderTaskFormTab(Logix.Task.FORMS[Logix.Task.READ_TYPE], {
    client: as,
    taskKey,
  });
  await awaitEditableForm();
  return rendered;
};

/** Deploys the task from its form, then closes the form. */
const deploy = async (taskKey: string) => {
  const { container, unmount } = await renderRead(taskKey);
  const deployed = await deployAndAwaitTask(
    client,
    container,
    taskKey,
    Logix.Task.READ_SCHEMAS,
  );
  await reportTaskStopped(client, deployed.payload);
  unmount();
  return deployed;
};

describe("Logix read task form", () => {
  it("should ask for a controller before it shows the channels", async () => {
    await createController(client);
    const draft = await createDraft(client, undefined, [createChannel("Rate")]);
    await renderRead(draft.key);
    expect(await screen.findByText("No device selected")).toBeTruthy();
    expect(screen.queryByLabelText("Tag")).toBeNull();
  });

  it("should create a channel for each tag", async () => {
    const controller = await createController(client);
    const prefix = uniqueName("Rate");
    const tags = [`Program:Main.${prefix}`, `${prefix}[3]`, `${prefix}.Valve`];
    const draft = await createDraft(client, controller.key, [
      createChannel(tags[0]),
      createChannel(tags[1], { dataType: "int16" }),
      createChannel(tags[2], { dataType: "boolean" }),
    ]);
    const { rack, config } = await deploy(draft.key);
    expect(rack).toBe(controller.rack);
    const keys = config.channels.map(({ channel }) => channel);
    const created = await Promise.all(
      keys.map(async (key) => await client.channels.retrieve(key)),
    );
    expect(created.map((c) => [c.handle, c.dataType.toString()])).toEqual([
      [handleOf(`Main_${prefix}`), "float32"],
      [handleOf(`${prefix}_3_`), "int16"],
      [handleOf(`${prefix}_Valve`), "boolean"],
    ]);
  });

  it("should keep the channels on a second deploy", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Rate")),
      createChannel(uniqueName("Level")),
    ]);
    const first = await deploy(draft.key);
    const second = await deploy(draft.key);
    expect(second.config.channels).toEqual(first.config.channels);
  });

  it("should read into the channel that the user picks", async () => {
    const picked = await client.channels.create({
      name: uniqueName("logix_pick"),
      dataType: "float32",
    });
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Rate")),
    ]);
    const { container } = await renderRead(draft.key);
    await pickChannel(
      await screen.findByRole("button", { name: "Channel" }),
      picked.handle,
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(picked.key);
  });

  it("should give two reads of one tag their own channels", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Rate");
    const draft = await createDraft(client, controller.key, [
      createChannel(tag),
      createChannel(tag),
    ]);
    const { config } = await deploy(draft.key);
    const names = await Promise.all(
      config.channels.map(
        async ({ channel }) => (await client.channels.retrieve(channel)).handle,
      ),
    );
    expect(names).toEqual([handleOf(tag), handleOf(`${tag}_2`)]);
  });

  it("should change the data type of the channel for a new data type", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Rate");
    const draft = await createDraft(client, controller.key, [createChannel(tag)]);
    const [before] = (await deploy(draft.key)).config.channels;
    const { container } = await renderRead(draft.key);
    await screen.findByText(tag);
    await selectFromDropdown("float32", "int32");
    await waitFor(async () => {
      const { dataType } = await client.channels.retrieve(before.channel);
      expect(dataType.toString()).toBe("int32");
    });
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.READ_SCHEMAS,
    );
    // Plots and other tasks keep getting data from the channel that they use.
    expect(config.channels).toMatchObject([
      { channel: before.channel, dataType: "int32" },
    ]);
  });

  it("should show and keep a channel whose data type changed elsewhere", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Rate");
    const draft = await createDraft(client, controller.key, [createChannel(tag)]);
    const [before] = (await deploy(draft.key)).config.channels;
    await client.channels.dispatch(before.channel, [
      channel.set({ path: ["data_type"], value: "float64" }),
    ]);
    const { container } = await renderRead(draft.key);
    expect(await screen.findByText("float64")).toBeTruthy();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(before.channel);
    const { dataType } = await client.channels.retrieve(before.channel);
    expect(dataType.toString()).toBe("float64");
  });

  it("should give an added channel the data type that the last one shows", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Rate")),
    ]);
    const [{ channel: key }] = (await deploy(draft.key)).config.channels;
    await client.channels.dispatch(key, [
      channel.set({ path: ["data_type"], value: "float64" }),
    ]);
    await renderRead(draft.key);
    await screen.findByText("float64");
    fireEvent.click(screen.getByText("Add channel"));
    await waitFor(() => expect(screen.getAllByText("float64")).toHaveLength(2));
  });

  it("should lock the data type of a channel that the user cannot edit", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Rate")),
      createChannel("", { dataType: "int16", disabled: true }),
    ]);
    await deploy(draft.key);
    const restricted = await createTestClientWithPolicy(client, [
      {
        name: "logix channels",
        objects: [
          channel.TYPE_RESOURCE_ID,
          logix.controller.TYPE_RESOURCE_ID,
          rack.TYPE_RESOURCE_ID,
          status.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      },
      {
        name: "logix task form",
        objects: [
          panel.TYPE_RESOURCE_ID,
          project.TYPE_RESOURCE_ID,
          task.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve", "create", "update"],
      },
    ]);
    onTestFinished(async () => await restricted.close());
    await renderRead(draft.key, restricted);
    await waitFor(async () =>
      expect(isPlutoDisabled(await findDialogTriggerByText("float32"))).toBe(true),
    );
    expect(isPlutoDisabled(await findDialogTriggerByText("int16"))).toBe(false);
  });

  it("should trim a typed tag and show the name of its new channel", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [createChannel("")]);
    await renderRead(draft.key);
    const tag = uniqueName("Rate");
    commitFieldInput(await screen.findByLabelText<HTMLInputElement>("Tag"), ` ${tag} `);
    expect(await screen.findByText(handleOf(tag))).toBeTruthy();
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Logix.Task.READ_SCHEMAS,
      });
      expect(config.channels[0].tag).toBe(tag);
    });
  });

  it("should name the new channel of a program tag after the program", async () => {
    const controller = await createController(client);
    const tag = uniqueName("Rate");
    const channels = [createChannel(`Program:Main.${tag}`)];
    const draft = await createDraft(client, controller.key, channels);
    await renderRead(draft.key);
    expect(await screen.findByText(handleOf(`Main_${tag}`))).toBeTruthy();
  });

  it("should not start with an enabled channel that has no tag", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [createChannel("")]);
    const { container } = await renderRead(draft.key);
    await clickFailedDeploy(container);
    await expectTagError(screen.getByLabelText("Tag"), "Tag is required");
  });

  it("should save the scale of a number tag, and offer none for a boolean", async () => {
    const s = await createScale(client);
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel("Rate"),
      createChannel("Open", { dataType: "boolean" }),
    ]);
    await renderRead(draft.key);
    // Only the input that reads a number offers a scale.
    const toggle = await screen.findByRole("button", { name: "Scaling: No scale" });
    fireEvent.click(toggle);
    await pickScale(s.name);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Logix.Task.READ_SCHEMAS,
      });
      expect(config.channels[0].scale).toBe(s.key);
    });
    expect(toggle.getAttribute("aria-label")).toBe(`Scaling: ${s.name}`);
    expect(screen.getAllByRole("region", { name: "Scaling" })).toHaveLength(1);
    fireEvent.click(toggle);
    expect(screen.queryByRole("region", { name: "Scaling" })).toBeNull();
  });

  it("should show the type and the scaling of an entry that names no type", async () => {
    const s = await createScale(client);
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Untyped"), { dataType: undefined }),
      createChannel(uniqueName("Scaled"), { dataType: undefined, scale: s.key }),
    ]);
    await renderRead(draft.key);
    expect(await screen.findByText("float32")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Scaling: No scale" })).toBeTruthy();
    expect(screen.getByText("float64")).toBeTruthy();
  });

  it("should pick a data type that keeps the fraction for a new scaled tag", async () => {
    const s = await createScale(client);
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Raw"), { dataType: "int32" }),
    ]);
    const { container } = await renderRead(draft.key);
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    await pickScale(s.name);
    expect(await screen.findByText("float64")).toBeTruthy();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.READ_SCHEMAS,
    );
    const { dataType } = await client.channels.retrieve(config.channels[0].channel);
    expect(dataType.toString()).toBe("float64");
  });

  it("should keep the data type of a channel that exists when its tag gets a scale", async () => {
    const s = await createScale(client);
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Raw"), { dataType: "int32" }),
    ]);
    const [{ channel: key }] = (await deploy(draft.key)).config.channels;
    await renderRead(draft.key);
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    await pickScale(s.name);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Logix.Task.READ_SCHEMAS,
      });
      expect(config.channels).toMatchObject([{ scale: s.key, dataType: "int32" }]);
    });
    const { dataType } = await client.channels.retrieve(key);
    expect(dataType.toString()).toBe("int32");
  });

  it("should let the user remove the scale of a tag that holds no number", async () => {
    const s = await createScale(client);
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel("Open", { dataType: "boolean", scale: s.key }),
    ]);
    await renderRead(draft.key);
    fireEvent.click(await screen.findByRole("button", { name: `Scaling: ${s.name}` }));
    await pickNoScale();
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Logix.Task.READ_SCHEMAS,
      });
      expect(config.channels[0].scale).toBeUndefined();
    });
    expect(screen.queryByRole("button", { name: /^Scaling:/ })).toBeNull();
  });

  it("should save the raw readings of a tag beside its values", async () => {
    const controller = await createController(client);
    const name = uniqueName("tank");
    const draft = await createDraft(client, controller.key, [
      createChannel("Rate", { name }),
    ]);
    const { container } = await renderRead(draft.key);
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    await saveRawReading();
    expect(await screen.findByText(`${name}_raw`)).toBeTruthy();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Logix.Task.READ_SCHEMAS,
    );
    await expectRawChannel(client, config.channels[0]);
  });

  it("should let the user turn off the raw readings of a tag that holds no number", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, [
      createChannel("Open", { dataType: "boolean", raw: { channel: 0 } }),
    ]);
    await renderRead(draft.key);
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: "Save raw reading" }));
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: /^Scaling:/ })).toBeNull(),
    );
  });

  it("should tare a float channel from its button while the task runs", async () => {
    const controller = await createController(client);
    const { key: channel } = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const draft = await createDraft(client, controller.key, [
      createChannel(uniqueName("Rate"), { channel }),
    ]);
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderRead(draft.key);
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [channel] });
  });

  it("should offer a redeploy after the task or its device changed", async () => {
    const controller = await createController(client);
    const draft = await createDraft(client, controller.key, []);
    await renderRead(draft.key);
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      "This task or its device changed since deploy. Redeploy to apply.",
    );
  });

  describe("drop", () => {
    const retrieveTags = async (taskKey: string) => {
      const { config } = await client.tasks.retrieve({
        key: taskKey,
        schemas: Logix.Task.READ_SCHEMAS,
      });
      return config.channels.map(({ tag, dataType }) => ({ tag, dataType }));
    };

    it("should add a channel with the data type of a dropped tag, once", async () => {
      const { controller } = await createBrowsedController(client, {
        tags: [createItem("Rate", { type: "DINT", dataType: "int32" })],
      });
      const draft = await createDraft(client, controller.key, []);
      await renderRead(draft.key);
      const tag = await screen.findByText("Rate");
      dragOnto(tag, screen.getByText(/^No channels in task/));
      const added = [{ tag: "Rate", dataType: "int32" }];
      await waitFor(async () => expect(await retrieveTags(draft.key)).toEqual(added));
      dragOnto(tag, await screen.findByLabelText("Tag"));
      fireEvent.click(screen.getByText("Add channel"));
      await waitFor(async () =>
        expect(await retrieveTags(draft.key)).toEqual([
          ...added,
          { tag: "", dataType: "int32" },
        ]),
      );
    });

    it("should put the channel of a dropped tag in the folder of the last one", async () => {
      const { controller } = await createBrowsedController(client, {
        tags: [createItem("Rate")],
      });
      const draft = await createDraft(client, controller.key, [
        createChannel("Speed", { name: "engine.speed" }),
      ]);
      await renderRead(draft.key);
      dragOnto(await screen.findByText("Rate"), await screen.findByLabelText("Tag"));
      await waitFor(async () => {
        const { config } = await client.tasks.retrieve({
          key: draft.key,
          schemas: Logix.Task.READ_SCHEMAS,
        });
        expect(config.channels.map(({ name }) => name)).toEqual([
          "engine.speed",
          "engine.",
        ]);
      });
    });

    it("should take nothing from the browser of another controller", async () => {
      const { controller } = await createBrowsedController(client, {
        tags: [createItem("Rate")],
      });
      const { controller: other } = await createBrowsedController(client, {
        tags: [createItem("Speed"), createStructure("Tank", 300)],
        structures: { 300: [createItem("Level")] },
      });
      const draft = await createDraft(client, controller.key, []);
      const Read = Logix.Task.FORMS[Logix.Task.READ_TYPE];
      const ReadBesideOther = (props: Task.FormTabProps) =>
        createElement(
          Fragment,
          null,
          createElement(Read, props),
          createElement(Logix.Controller.Browser, { controller: other }),
        );
      await renderTaskFormTab(ReadBesideOther, { client, taskKey: draft.key });
      await awaitEditableForm();
      const list = await screen.findByText(/^No channels in task/);
      dragOnto(await screen.findByText("Speed"), list);
      dragOnto(await screen.findByText("Tank"), list);
      dragOnto(await screen.findByText("Rate"), list);
      await waitFor(async () =>
        expect(await retrieveTags(draft.key)).toEqual([
          { tag: "Rate", dataType: "float32" },
        ]),
      );
      expect(screen.queryByText("Add 1 tag from Tank?")).toBeNull();
    });

    it("should show no browser and take no drop in preview", async () => {
      const { controller } = await createBrowsedController(client, {
        tags: [createItem("Rate")],
      });
      const draft = await createDraft(client, controller.key, []);
      const Read = Logix.Task.FORMS[Logix.Task.READ_TYPE];
      const ReadBesideBrowser = (props: Task.FormTabProps) =>
        createElement(
          Fragment,
          null,
          createElement(Read, props),
          createElement(Logix.Controller.Browser, { controller }),
        );
      const scan = await client.tasks.retrieve({
        type: "logix_scan",
        rack: controller.rack,
        one: true,
      });
      await renderTaskFormTab(ReadBesideBrowser, {
        client,
        as: await createTaskReadOnlyClient(
          client,
          [logix.controller.TYPE_RESOURCE_ID, status.TYPE_RESOURCE_ID],
          [task.resourceID(scan.key)],
        ),
        taskKey: draft.key,
      });
      const list = await screen.findByText(/^No channels in task/);
      dragOnto(await screen.findByText("Rate"), list);
      expect(screen.getByText(/^No channels in task/)).toBeTruthy();
      expect(screen.getAllByPlaceholderText("Filter tags")).toHaveLength(1);
    });

    it("should ask, then add a channel for each member of a dropped structure", async () => {
      const { controller } = await createBrowsedController(client, {
        tags: [createStructure("Tank", 300)],
        structures: {
          300: [
            createItem("Level"),
            createItem("Full", { type: "BOOL", dataType: "boolean" }),
          ],
        },
      });
      const draft = await createDraft(client, controller.key, [
        createChannel("tank.level"),
      ]);
      await renderRead(draft.key);
      dragOnto(await screen.findByText("Tank"), await screen.findByLabelText("Tag"));
      await screen.findByText("Add 1 tag from Tank?");
      expect(await retrieveTags(draft.key)).toHaveLength(1);
      fireEvent.click(screen.getByRole("button", { name: "Add" }));
      await waitFor(async () =>
        expect(await retrieveTags(draft.key)).toEqual([
          { tag: "tank.level", dataType: undefined },
          { tag: "Tank.Full", dataType: "boolean" },
        ]),
      );
    });
  });
});
