// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, TimeSpan, TimeStamp, video } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Video } from "@/feature/video";
import { client, createCameraChannel, renderVideo } from "@/feature/video/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { getIconButton, openContextMenu, pickOption } from "@/testutil";

const roles = new RoleClients(client);

const { Toolbar } = Video.TABS[video.TYPE_RESOURCE_ID.type];

await Toolbar.preload();

describe("Video toolbar", () => {
  it("should show the name of the view and its channel", async () => {
    const channel = await createCameraChannel();
    await renderVideo(Toolbar, { video: { channel: channel.key } });
    expect(await screen.findByText("Pad camera")).toBeTruthy();
    expect(await screen.findByText(channel.name)).toBeTruthy();
  });

  it("should select a video channel, and offer no other", async () => {
    const name = uniqueName("stand");
    const camera = await client.channels.create({
      name: `${name}_camera`,
      dataType: DataType.VIDEO,
      virtual: true,
    });
    await client.channels.create({
      name: `${name}_pressure`,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    const { key } = await renderVideo(Toolbar);
    fireEvent.click(await screen.findByText("Select channel"));
    // Fails if the list also offers the pressure channel.
    await pickOption(name, "Search channels...");
    await waitFor(async () =>
      expect((await client.videos.retrieve(key)).channel).toBe(camera.key),
    );
  });

  it("should offer the channels of its project and the global ones", async () => {
    const { key } = await renderVideo(Toolbar);
    const { project } = await client.videos.retrieve(key);
    const prefix = await createInEachScope(
      client,
      project,
      async (name, project) =>
        await client.channels.create({
          name,
          dataType: DataType.VIDEO,
          virtual: true,
          project,
        }),
    );
    fireEvent.click(await screen.findByText("Select channel"));
    await expectScopedOptions(prefix, "Search channels...");
  });

  it("should clear the channel", async () => {
    const channel = await createCameraChannel();
    const { key } = await renderVideo(Toolbar, { video: { channel: channel.key } });
    fireEvent.click(await screen.findByRole("button", { name: /^Clear/ }));
    await waitFor(async () =>
      expect((await createTestClient().videos.retrieve(key)).channel).toBeUndefined(),
    );
  });

  it("should select a range, and say Live without one", async () => {
    const range = await createTestRange(client);
    const { key } = await renderVideo(Toolbar);
    fireEvent.click(await screen.findByText("Live"));
    const dialog = await screen.findByRole("dialog");
    await pickOption(range.name, "Search ranges...", dialog);
    const reader = createTestClient();
    await waitFor(async () =>
      expect((await reader.videos.retrieve(key)).range).toBe(range.key),
    );
    fireEvent.click(await screen.findByRole("button", { name: /^Clear/ }));
    await waitFor(async () =>
      expect((await reader.videos.retrieve(key)).range).toBeUndefined(),
    );
    // The field already shows the icon of a range.
    expect((await screen.findByText("Live")).querySelector("svg")).toBeNull();
  });

  it("should list Live under the ranges, and go back to it", async () => {
    const range = await createTestRange(client);
    const { key } = await renderVideo(Toolbar, { video: { range: range.key } });
    fireEvent.click(await screen.findByText(range.name));
    fireEvent.click(await screen.findByRole("option", { name: "Live" }));
    await waitFor(async () =>
      expect((await createTestClient().videos.retrieve(key)).range).toBeUndefined(),
    );
  });

  it("should open the range menu on the chosen range", async () => {
    const range = await createTestRange(client);
    await renderVideo(Toolbar, { video: { range: range.key } });
    await screen.findByText(range.name);
    await openContextMenu(range.name);
    expect(await screen.findByRole("menuitem", { name: "Labels" })).toBeTruthy();
  });

  it("should open the range menu on a range in the list, not on Live, and close the list once an item acts", async () => {
    const range = await createTestRange(client);
    await renderVideo(Toolbar, { video: { range: range.key } });
    fireEvent.click(await screen.findByText(range.name));
    fireEvent.contextMenu(await screen.findByRole("option", { name: "Live" }));
    await act(async () => {});
    expect(screen.queryByRole("menu")).toBeNull();
    const list = screen.getByRole("listbox");
    await openContextMenu(() => within(list).getByText(range.name));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Favorite" }));
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("should list the newest range first", async () => {
    // Later than the ranges of every other spec, so they fill the top of the list.
    const start = TimeStamp.now().add(TimeSpan.days(20_000));
    const prefix = uniqueName("fire");
    const created = await client.ranges.create(
      [2, 4, 1, 3].map((day) => ({
        name: `${prefix}_${day}`,
        timeRange: start.add(TimeSpan.days(day)).spanRange(TimeSpan.HOUR),
      })),
    );
    onTestFinished(async () => {
      await client.ranges.delete(created.map(({ key }) => key));
    });
    await renderVideo(Toolbar);
    fireEvent.click(await screen.findByText("Live"));
    const listed = await screen.findAllByText(new RegExp(`^${prefix}`));
    expect(listed.map((e) => e.textContent)).toEqual(
      [4, 3, 2, 1].map((day) => `${prefix}_${day}`),
    );
  });

  it("should not say Live for a deleted range", async () => {
    const range = await client.ranges.create({
      name: uniqueName("fire"),
      timeRange: TimeStamp.now().spanRange(TimeSpan.HOUR),
    });
    await client.ranges.delete(range.key);
    await renderVideo(Toolbar, { video: { range: range.key } });
    expect(await screen.findByText("Deleted range")).toBeTruthy();
    expect(screen.queryByText("Live")).toBeNull();
  });

  it("should offer to export the view", async () => {
    await renderVideo(Toolbar);
    await screen.findByText("Pad camera");
    expect(getIconButton(document, "export")).toBeTruthy();
  });

  it("should keep the channel from a viewer", async () => {
    const channel = await createCameraChannel();
    await renderVideo(Toolbar, {
      video: { channel: channel.key },
      as: await roles.get("Viewer"),
    });
    const trigger = (await screen.findByText(channel.name)).closest("button");
    await waitFor(() => expect(trigger?.getAttribute("aria-disabled")).toBe("true"));
  });
});
