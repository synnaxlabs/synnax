// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  framer,
  panel,
  project,
  rack as rackClient,
  rtsp,
  status,
  task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";
import { createCamera, createRack } from "@/feature/rtsp/testutil";
import {
  awaitEditableForm,
  clickDeploy,
  clickFailedDeploy,
  deployAndAwaitTask,
  expectRedeployTooltip,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import { createTestClientWithGrants } from "@/testutil";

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

  const createVideoChannel = async (name = uniqueName("video")) =>
    await client.channels.create({ name, dataType: "video" });

  it("should ask for a camera before it shows the stream", async () => {
    await createCamera(client, rack.key);
    await renderRead((await createRead({})).key);
    expect(await screen.findByText("No device selected")).toBeTruthy();
    expect(screen.queryByText("Path")).toBeNull();
  });

  it("should create the channel that it shows, and bind it to the stream", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    expect(await screen.findByText(`${camera.name}_video`)).toBeTruthy();
    const deployed = await deployAndAwaitTask(
      client,
      container,
      t.key,
      RTSP.Task.READ_SCHEMAS,
    );
    expect(deployed.rack).toBe(rack.key);
    const { reads } = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(reads).toEqual([expect.objectContaining({ path: "/live" })]);
    const ch = await client.channels.retrieve(reads[0].channel);
    expect(ch.name).toBe(`${camera.name}_video`);
    expect(ch.dataType.toString()).toBe("video");
    expect(ch.virtual).toBe(false);
    expect(deployed.config.dataSavingDisabled).toBe(false);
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

  it("should number the channel of a second stream and keep the first", async () => {
    const camera = await createCamera(client, rack.key);
    const first = await createVideoChannel(`${camera.name}_video`);
    const main = { key: "main", path: "/main", channel: first.key };
    await client.rtsp.cameras.dispatch(
      camera.key,
      rtsp.camera.insert({ path: ["reads"], value: main }),
    );
    const t = await createRead({ device: camera.key, path: "/sub" });
    const { container } = await renderRead(t.key);
    expect(await screen.findByText(`${camera.name}_video_2`)).toBeTruthy();
    await deployAndAwaitTask(client, container, t.key, RTSP.Task.READ_SCHEMAS);
    const { reads } = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(reads).toHaveLength(2);
    expect(reads).toContainEqual(main);
  });

  it("should keep the channel that the camera binds to the stream", async () => {
    const ch = await createVideoChannel();
    const reads = [{ key: "main", path: "/live", channel: ch.key }];
    const camera = await createCamera(client, rack.key, { reads });
    const t = await createRead({ device: camera.key, path: "/live" });
    const { container } = await renderRead(t.key);
    expect(await screen.findByText(ch.name)).toBeTruthy();
    await deployAndAwaitTask(client, container, t.key, RTSP.Task.READ_SCHEMAS);
    const stored = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(stored.reads).toEqual(reads);
    const { name } = camera;
    await expect(
      client.channels.retrieve({ name: [`${name}_video`] }),
    ).resolves.toEqual([]);
  });

  it("should follow the path to the channel of another stream", async () => {
    const ch = await createVideoChannel();
    const reads = [{ key: "sub", path: "/sub", channel: ch.key }];
    const camera = await createCamera(client, rack.key, { reads });
    const t = await createRead({ device: camera.key, path: "/main" });
    await renderRead(t.key);
    expect(await screen.findByText(`${camera.name}_video`)).toBeTruthy();
    fireEvent.change(screen.getByLabelText(/^Path/), { target: { value: "/sub" } });
    expect(await screen.findByText(ch.name)).toBeTruthy();
  });

  it("should number the channel of a new path after a deploy took the name", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/main" });
    const { container } = await renderRead(t.key);
    await deployAndAwaitTask(client, container, t.key, RTSP.Task.READ_SCHEMAS);
    fireEvent.change(screen.getByLabelText(/^Path/), { target: { value: "/sub" } });
    expect(await screen.findByText(`${camera.name}_video_2`)).toBeTruthy();
  });

  it("should warn of a password in the path and still deploy", async () => {
    const camera = await createCamera(client, rack.key);
    const path = "/live?user=viewer&password=x";
    const t = await createRead({ device: camera.key, path });
    const { container } = await renderRead(t.key);
    await deployAndAwaitTask(client, container, t.key, RTSP.Task.READ_SCHEMAS);
    expect(await screen.findByText(/can read the password in the path/)).toBeTruthy();
    const { reads } = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(reads.map((r) => r.path)).toEqual([path]);
  });

  it.each([
    ["no channel", false],
    ["a channel", true],
  ])(
    "should follow a camera with %s for the path to its new rack",
    async (_, bound) => {
      const reads = bound
        ? [{ key: "main", path: "/live", channel: (await createVideoChannel()).key }]
        : [];
      const camera = await createCamera(client, rack.key, { reads });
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
    },
  );

  it("should name the device in the redeploy tooltip", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    await renderRead(t.key);
    await reportTaskRunning(client, t, "stale");
    await expectRedeployTooltip(
      "This task or its device changed since deploy. Redeploy to apply.",
    );
  });

  it("should delete the new channel when the camera refuses the binding", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key, path: "/live" });
    const operator = await createTestClientWithGrants(client, {
      retrieve: [
        channel.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
        project.TYPE_RESOURCE_ID,
        rackClient.TYPE_RESOURCE_ID,
        rtsp.camera.TYPE_RESOURCE_ID,
        status.TYPE_RESOURCE_ID,
        task.TYPE_RESOURCE_ID,
      ],
      create: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
      update: [task.TYPE_RESOURCE_ID],
      delete: [channel.TYPE_RESOURCE_ID],
    });
    const { container } = await renderRead(t.key, operator);
    await screen.findByText(`${camera.name}_video`);
    await clickFailedDeploy(container);
    expect(await screen.findByText(/cannot update rtsp_camera/)).toBeTruthy();
    await waitFor(async () =>
      expect(
        await client.channels.retrieve({ name: [`${camera.name}_video`] }),
      ).toEqual([]),
    );
  });

  it("should require a path before it creates a channel", async () => {
    const camera = await createCamera(client, rack.key);
    const t = await createRead({ device: camera.key });
    const { container } = await renderRead(t.key);
    await clickDeploy(container);
    expect(await screen.findByText("Path is required")).toBeTruthy();
    const { reads } = await client.rtsp.cameras.retrieve({ key: camera.key });
    expect(reads).toEqual([]);
  });

  it("should escape the camera name in the name of the channel", async () => {
    const name = `${uniqueName("Stand")} (north)`;
    const camera = await createCamera(client, rack.key, { name });
    const t = await createRead({ device: camera.key, path: "/live" });
    await renderRead(t.key);
    const expected = `${channel.escapeInvalidName(name)}_video`;
    expect(await screen.findByText(expected)).toBeTruthy();
  });
});
