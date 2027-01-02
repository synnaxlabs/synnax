// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, sift, task } from "@synnaxlabs/client";
import {
  createRunningRack,
  createTestClient,
  newCalculatedChannel,
  newStoredChannel,
} from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Sift } from "@/feature/sift";
import { createRack, createSiftEnvironment } from "@/feature/sift/testutil";
import { chooseChannel, searchChooser } from "@/platform/channel/testutil";
import { createTestLabel } from "@/platform/label/testutil";
import { createInEachScope } from "@/platform/project/testutil";
import {
  answerNextCommand,
  awaitEditableForm,
  createTaskReadOnlyClient,
  deployAndAwaitTask,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
} from "@/platform/task/testutil";
import { findDialogTriggerByText, pickOption } from "@/testutil";

const client = createTestClient();

await preloadForms(Sift.Task.FORMS);

const ZERO_DRAFT: task.New<Sift.Task.StreamSchemas> = {
  name: "Sift stream task",
  type: Sift.Task.STREAM_TYPE,
  config: Sift.Task.STREAM_SCHEMAS.config.parse({}),
};

const renderStream = async (options: RenderTaskFormTabOptions = {}) => {
  const rendered = await renderTaskFormTab(Sift.Task.FORMS[Sift.Task.STREAM_TYPE], {
    client,
    task: ZERO_DRAFT,
    ...options,
  });
  await awaitEditableForm();
  return rendered;
};

describe("Sift stream form", () => {
  it("should show the asset, channel, and label fields", async () => {
    await renderStream();
    expect(await screen.findByRole("button", { name: /Create asset/ })).toBeTruthy();
    expect(await screen.findByPlaceholderText("Search channels...")).toBeTruthy();
    expect(
      screen.getByText("A range with one of these labels becomes a Sift run"),
    ).toBeTruthy();
  });

  it("should offer the channels of its project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.channels.create({ name, dataType: DataType.FLOAT32, project }),
    );
    await renderStream({
      task: { ...ZERO_DRAFT, project: own.key },
      project: own.key,
    });
    await searchChooser(prefix);
    await screen.findByRole("checkbox", { name: `Select ${prefix}_own` });
    await screen.findByRole("checkbox", { name: `Select ${prefix}_global` });
    expect(
      screen.queryByRole("checkbox", { name: `Select ${prefix}_other` }),
    ).toBeNull();
  });

  it("should offer a global task only the global channels", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) =>
        await client.channels.create({ name, dataType: DataType.FLOAT32, project }),
    );
    await renderStream();
    await searchChooser(prefix);
    await screen.findByRole("checkbox", { name: `Select ${prefix}_global` });
    expect(screen.queryByRole("checkbox", { name: `Select ${prefix}_own` })).toBeNull();
  });

  it("should start the task on the rack of its environment", async () => {
    const rack = await createRack(client);
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const data = await newStoredChannel(client);
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: {
          ...ZERO_DRAFT.config,
          device: dev.key,
          asset: "Test stand 1",
          channels: [data.key],
        },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const { container } = await renderStream({ taskKey: t.key });
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      Sift.Task.STREAM_SCHEMAS,
    );
    expect(deployed.rack).toBe(rack.key);
    expect(deployed.config).toMatchObject({
      device: dev.key,
      asset: "Test stand 1",
      channels: [data.key],
    });
  });

  it("should start a new task at the last asset of its environment", async () => {
    const rack = await createRunningRack(client, "sift");
    const scan = await rack.createTask({
      name: uniqueName("sift_scan"),
      type: sift.SCAN_TYPE,
      config: {},
    });
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const { answered } = await answerNextCommand(client, scan, {
      type: Sift.Environment.LIST_ASSETS_COMMAND_TYPE,
      data: { assets: ["rig", "stand"], last: "stand" },
    });
    await renderStream({
      task: { ...ZERO_DRAFT, config: { ...ZERO_DRAFT.config, device: dev.key } },
    });
    await answered;
    expect(await findDialogTriggerByText("stand")).toBeTruthy();
  });

  it("should keep the saved asset of a task", async () => {
    const rack = await createRunningRack(client, "sift");
    const scan = await rack.createTask({
      name: uniqueName("sift_scan"),
      type: sift.SCAN_TYPE,
      config: {},
    });
    const dev = await createSiftEnvironment(client, { rack: rack.key });
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: { ...ZERO_DRAFT.config, device: dev.key, asset: "rig" },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const { answered } = await answerNextCommand(client, scan, {
      type: Sift.Environment.LIST_ASSETS_COMMAND_TYPE,
      data: { assets: ["rig", "stand"], last: "stand" },
    });
    await renderStream({ taskKey: t.key });
    await answered;
    fireEvent.click(await findDialogTriggerByText("rig"));
    expect(await screen.findByText("stand")).toBeTruthy();
    expect(await findDialogTriggerByText("rig")).toBeTruthy();
  });

  it("should show the saved asset without Create asset to a user who cannot edit", async () => {
    const dev = await createSiftEnvironment(client);
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: { ...ZERO_DRAFT.config, device: dev.key, asset: "Test stand 1" },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    await renderTaskFormTab(Sift.Task.FORMS[Sift.Task.STREAM_TYPE], {
      client,
      taskKey: t.key,
      as: await createTaskReadOnlyClient(client),
    });
    expect(await screen.findByText("Test stand 1")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Create asset/ })).toBeNull();
  });

  it("should not list the assets for a user who cannot edit", async () => {
    const dev = await createSiftEnvironment(client);
    const t = await client.tasks.create(
      { ...ZERO_DRAFT, config: { ...ZERO_DRAFT.config, device: dev.key } },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const messages: string[] = [];
    await renderTaskFormTab(Sift.Task.FORMS[Sift.Task.STREAM_TYPE], {
      client,
      taskKey: t.key,
      as: await createTaskReadOnlyClient(client),
      onStatuses: (next) => messages.push(...next.map((s) => s.message)),
    });
    await sleep.sleep(TimeSpan.seconds(1));
    expect(messages).not.toContain("Failed to list Sift assets");
  });

  it("should not say Sift has no assets when the list fails", async () => {
    const dev = await createSiftEnvironment(client);
    await renderStream({
      task: { ...ZERO_DRAFT, config: { ...ZERO_DRAFT.config, device: dev.key } },
    });
    fireEvent.click(await findDialogTriggerByText("Select asset"));
    expect(await screen.findByText("Failed to list assets")).toBeTruthy();
    expect(screen.queryByText("No assets in Sift")).toBeNull();
  });

  it("should keep the asset when another client changes the environment", async () => {
    const rack = await createRunningRack(client, "sift");
    const scan = await rack.createTask({
      name: uniqueName("sift_scan"),
      type: sift.SCAN_TYPE,
      config: {},
    });
    const first = await createSiftEnvironment(client, { rack: rack.key });
    const second = await createSiftEnvironment(client, { rack: rack.key });
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: { ...ZERO_DRAFT.config, device: first.key, asset: "rig" },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const { answered: listedFirst } = await answerNextCommand(client, scan, {
      type: Sift.Environment.LIST_ASSETS_COMMAND_TYPE,
      data: { assets: ["rig", "stand"], last: "stand" },
    });
    await renderStream({ taskKey: t.key });
    await listedFirst;
    const { answered: listedSecond } = await answerNextCommand(client, scan, {
      type: Sift.Environment.LIST_ASSETS_COMMAND_TYPE,
      data: { assets: ["pad"], last: "pad" },
    });
    const other = createTestClient();
    await other.tasks.retrieve({ key: t.key });
    expect(
      await other.tasks.dispatch(
        t.key,
        task.set({ path: ["config", "device"], value: second.key }),
      ),
    ).toBe(true);
    await listedSecond;
    fireEvent.click(await findDialogTriggerByText("rig"));
    // The option shows once the field reads the assets of the new environment.
    expect(await screen.findByText("pad")).toBeTruthy();
    expect(await findDialogTriggerByText("rig")).toBeTruthy();
  });

  it("should save the labels that the user picks", async () => {
    const dev = await createSiftEnvironment(client);
    const data = await newStoredChannel(client);
    const hotfire = await createTestLabel(client, {
      name: uniqueName("hotfire"),
      color: { type: "fixed", value: "#FF0000" },
    });
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: {
          ...ZERO_DRAFT.config,
          device: dev.key,
          asset: "Test stand 1",
          channels: [data.key],
        },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const { container } = await renderStream({ taskKey: t.key });
    fireEvent.click(await screen.findByText("Select labels"));
    await pickOption(hotfire.name, "Search labels...");
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      Sift.Task.STREAM_SCHEMAS,
    );
    expect(deployed.config.labels).toEqual([hotfire.key]);
  });

  it("should stack the channels and the runs in a narrow form, each whole", async () => {
    const { container } = await renderStream();
    const box = container.firstElementChild;
    assert(box instanceof HTMLElement);
    const channels = await screen.findByRole("tree", { name: "Channels" });
    const runs = screen.getByText("Runs");
    const boundsOf = (el: HTMLElement) => el.getBoundingClientRect();
    expect(boundsOf(runs).left).toBeGreaterThan(boundsOf(channels).right);
    box.style.width = "600px";
    box.style.height = "500px";
    await waitFor(() =>
      expect(boundsOf(runs).top).toBeGreaterThan(boundsOf(channels).bottom),
    );
    const details = runs.closest<HTMLElement>(".console-sift-stream__details")!;
    expect(details.scrollHeight).toBe(details.clientHeight);
  });

  it("should save the channels that the user picks", async () => {
    const dev = await createSiftEnvironment(client);
    const data = await newStoredChannel(client);
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: { ...ZERO_DRAFT.config, device: dev.key, asset: "Test stand 1" },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    const { container } = await renderStream({ taskKey: t.key });
    await chooseChannel(data.name);
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      Sift.Task.STREAM_SCHEMAS,
    );
    expect(deployed.config.channels).toEqual([data.key]);
  });

  it("should show only the channels of the task to a user who cannot edit", async () => {
    const dev = await createSiftEnvironment(client);
    const [data, other] = await Promise.all([
      newStoredChannel(client),
      newStoredChannel(client),
    ]);
    const t = await client.tasks.create(
      {
        ...ZERO_DRAFT,
        config: { ...ZERO_DRAFT.config, device: dev.key, channels: [data.key] },
      },
      Sift.Task.STREAM_SCHEMAS,
      { renameIfTaken: true },
    );
    await renderTaskFormTab(Sift.Task.FORMS[Sift.Task.STREAM_TYPE], {
      client,
      taskKey: t.key,
      as: await createTaskReadOnlyClient(client),
    });
    expect(await screen.findByText(data.name)).toBeTruthy();
    expect(screen.queryByText(other.name)).toBeNull();
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("should not list calculated channels or video, which Sift cannot store", async () => {
    const prefix = uniqueName("sift_stored");
    const [data, video] = await client.channels.create([
      {
        name: `${prefix}_data`,
        dataType: DataType.FLOAT64,
      },
      { name: `${prefix}_video`, dataType: DataType.VIDEO },
    ]);
    await newCalculatedChannel(client, `return ${data.name} * 2`, `${prefix}_calc`);
    await renderStream();
    await searchChooser(prefix);
    const check = (name: string) => ({ name: `Select ${name}` });
    expect(await screen.findByRole("checkbox", check(data.name))).toBeTruthy();
    expect(screen.queryByRole("checkbox", check(`${prefix}_calc`))).toBeNull();
    expect(screen.queryByRole("checkbox", check(video.name))).toBeNull();
  });

  it("should show the progress of the stream once the Core writes it", async () => {
    const t = await client.tasks.create(ZERO_DRAFT, Sift.Task.STREAM_SCHEMAS, {
      renameIfTaken: true,
    });
    await renderStream({ taskKey: t.key });
    const description = "Sent 12 samples to asset Test stand 1 since the task started.";
    await client.statuses.set({
      key: `${Sift.Task.PROGRESS_KEY_PREFIX}${t.key}`,
      name: t.name,
      variant: "info",
      message: "Sent to Sift",
      description,
      time: TimeStamp.now().sub(TimeSpan.days(2)),
    });
    expect(await screen.findByText(description)).toBeTruthy();
    expect(screen.getByText("Sent to Sift")).toBeTruthy();
    expect(treatment(screen.getByText(/^2d/))).toBe("numeric");
  });
});
