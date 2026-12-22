// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { video } from "@synnaxlabs/client";
import { RoleClients } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Video } from "@/feature/video";
import { client, createCameraChannel, renderVideo } from "@/feature/video/testutil";
import { Session } from "@/session";

const roles = new RoleClients(client);

const { Content } = Video.TABS[video.TYPE_RESOURCE_ID.type];

await Content.preload();

const PAUSE = { name: "Pause video" };

describe("Video tab content", () => {
  it("should offer to select a channel when the view has none", async () => {
    const { store } = await renderVideo(Content);
    expect(await screen.findByText("No channel selected")).toBeTruthy();
    expect(screen.queryByRole("button", PAUSE)).toBeNull();
    fireEvent.click(screen.getByText("Select channel"));
    await waitFor(() =>
      expect(
        Object.values(store.getState()[Session.Nav.SLICE_NAME].windows).map(
          (window) => window?.bottom.visible,
        ),
      ).toEqual([true]),
    );
  });

  it("should wait for a picture when the view has a channel", async () => {
    const { key: channel } = await createCameraChannel();
    await renderVideo(Content, { video: { channel } });
    expect(await screen.findByText("Waiting for a keyframe")).toBeTruthy();
    expect(screen.queryByText("No channel selected")).toBeNull();
  });

  it("should pause and return to live", async () => {
    const { key: channel } = await createCameraChannel();
    await renderVideo(Content, { video: { channel } });
    fireEvent.click(await screen.findByRole("button", PAUSE));
    expect(await screen.findByText("Paused")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", PAUSE));
    expect(await screen.findByText("Waiting for a keyframe")).toBeTruthy();
  });

  it("should let a viewer pause", async () => {
    const { key: channel } = await createCameraChannel();
    await renderVideo(Content, {
      video: { channel },
      as: await roles.get("Viewer"),
    });
    fireEvent.click(await screen.findByRole("button", PAUSE));
    expect(await screen.findByText("Paused")).toBeTruthy();
  });
});
