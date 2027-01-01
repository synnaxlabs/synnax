// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, rtsp, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { handleOf } from "@/platform/channel/testutil";
import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import {
  awaitEditableForm,
  clickDeploy,
  commitFieldInput,
  deployAndAwaitTask,
  expectRedeployTooltip,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";

const client = createTestClient();

await preloadForms(RTSP.Task.FORMS);

const createRead = async (
  config: Partial<rtsp.ReadConfig>,
): Promise<task.Task<RTSP.Task.ReadSchemas>> =>
  await client.tasks.create(
    {
      name: uniqueName("RTSP read task"),
      type: RTSP.Task.READ_TYPE,
      config: RTSP.Task.READ_SCHEMAS.config.parse(config),
    },
    RTSP.Task.READ_SCHEMAS,
  );

const renderRead = async (taskKey: task.Key, as = client) => {
  const rendered = await renderTaskFormTab(RTSP.Task.FORMS[RTSP.Task.READ_TYPE], {
    client,
    as,
    taskKey,
  });
  await awaitEditableForm();
  return rendered;
};

describe("RTSP read form", async () => {
  const rack = await createRack(client);

  it("should ask for a camera before it shows the stream", async () => {
    await createCamera(client, rack.key);
    await renderRead((await createRead({})).key);
    expect(await screen.findByText("No device selected")).toBeTruthy();
    expect(screen.queryByText("Path")).toBeNull();
  });

  it("should create the channel that it shows", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    await screen.findByPlaceholderText(`${camera.name}_video`);
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    expect(deployed.rack).toBe(rack.key);
    const ch = await client.channels.retrieve(deployed.config.channel);
    expect(ch.handle).toBe(handleOf(`${camera.name}_video`));
    expect(ch.dataType.toString()).toBe("video");
    expect(ch.virtual).toBe(false);
    expect(deployed.config.dataSavingDisabled).toBe(false);
  });

  it("should create the channel in the folder that its name gives", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    const path = `${uniqueName("stand")}.north.video`;
    commitFieldInput(await screen.findByLabelText("Channel name"), path);
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    const [made] = await client.channels.lookUp([deployed.config.channel], {
      includePath: true,
    });
    expect(made.path).toBe(path);
  });

  it("should warn about the size of the video while data saving is on", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    const size = /108 GB a day/;
    expect(await screen.findByText(size)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Data saving" }));
    await waitFor(() => expect(screen.queryByText(size)).toBeNull());
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    expect(deployed.config.dataSavingDisabled).toBe(true);
  });

  it("should warn of a password in the path and still deploy", async () => {
    const camera = await createCamera(client, rack.key);
    const path = "/live?user=viewer&password=x";
    const t = await createRead({ device: camera.key, path });
    const { container } = await renderRead(t.key);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    expect(await screen.findByText(/can read the password in the path/)).toBeTruthy();
    expect(config.path).toBe(path);
  });

  it("should follow the camera to its new rack", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    expect(t.rack).toBe(rack.key);
    const other = await createRack(client);
    await client.rtsp.cameras.dispatch(
      camera.key,
      rtsp.camera.set({ path: ["rack"], value: other.key }),
    );
    const { container } = await renderRead(t.key);
    await clickDeploy(container);
    await waitFor(async () =>
      expect((await client.tasks.retrieve({ key: t.key })).rack).toBe(other.key),
    );
  });

  it("should record to the channel that the user picks", async () => {
    const picked = await client.channels.create({
      name: uniqueName("video_pick"),
      dataType: "video",
    });
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    await selectFromDropdown("New channel", picked.handle, "Search channels...");
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    expect(deployed.config.channel).toBe(picked.key);
  });

  it("should name the device in the redeploy tooltip", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    await renderRead(t.key);
    await reportTaskRunning(client, t, "stale");
    await expectRedeployTooltip(
      "This task or its device changed since deploy. Redeploy to apply.",
    );
  });

  it("should require a path before it creates a channel", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key });
    const { container } = await renderRead(t.key);
    await clickDeploy(container);
    expect(await screen.findByText("Path is required")).toBeTruthy();
    await expect(
      client.channels.retrieve({ handle: [`${camera.name}_video`] }),
    ).resolves.toEqual([]);
  });

  it("should escape the camera name in the name of the channel", async () => {
    const name = `${uniqueName("Stand")} (north)`;
    const camera = await createCamera(client, rack.key, { name });
    const t = await createRead({ device: camera.key, path: "/live" });
    await renderRead(t.key);
    await screen.findByPlaceholderText(`${channel.escapeInvalidName(name)}_video`);
  });
});
