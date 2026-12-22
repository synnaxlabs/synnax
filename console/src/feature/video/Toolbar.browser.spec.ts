// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, video } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Video } from "@/feature/video";
import { client, createCameraChannel, renderVideo } from "@/feature/video/testutil";
import { getIconButton } from "@/testutil";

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
    fireEvent.change(await screen.findByPlaceholderText(/Search/), {
      target: { value: name },
    });
    const option = await screen.findByText(camera.name);
    expect(screen.queryByText(`${name}_pressure`)).toBeNull();
    fireEvent.click(option);
    await waitFor(async () =>
      expect((await client.videos.retrieve(key)).channel).toBe(camera.key),
    );
  });

  it("should clear the channel", async () => {
    const channel = await createCameraChannel();
    const { key } = await renderVideo(Toolbar, { video: { channel: channel.key } });
    fireEvent.click(await screen.findByRole("button", { name: /^Clear/ }));
    await waitFor(async () =>
      expect((await createTestClient().videos.retrieve(key)).channel).toBeUndefined(),
    );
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
