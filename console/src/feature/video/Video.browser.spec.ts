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
import { Video as PVideo } from "@synnaxlabs/pluto";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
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

  it("should not offer a viewer to select a channel", async () => {
    await renderVideo(Content, { as: await roles.get("Viewer") });
    expect(await screen.findByText("No channel selected")).toBeTruthy();
    expect(screen.queryByText("Select channel")).toBeNull();
  });

  it("should not pause from the keyboard while the view has no channel", async () => {
    const { key } = await renderVideo(Content, {
      bindings: { [PVideo.PAUSE_COMMAND]: ["H"] },
    });
    await screen.findByText("No channel selected");
    const press = () => {
      fireEvent.keyDown(document.body, { key: "h", code: "KeyH" });
      fireEvent.keyUp(document.body, { key: "h", code: "KeyH" });
    };
    press();
    const { key: channel } = await createCameraChannel();
    await act(
      async () =>
        await client.videos.dispatch(
          key,
          video.set({ path: ["channel"], value: channel }),
        ),
    );
    expect(await screen.findByText("Waiting for a keyframe")).toBeTruthy();
    press();
    expect(await screen.findByText("Paused")).toBeTruthy();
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

  it("should say beside the pause button that the picture is paused", async () => {
    const { key: channel } = await createCameraChannel();
    await renderVideo(Content, { video: { channel }, live: true });
    const controls = within(await screen.findByRole("toolbar"));
    fireEvent.click(await controls.findByRole("button", PAUSE));
    expect(await controls.findByText("Paused")).toBeTruthy();
    fireEvent.click(controls.getByRole("button", PAUSE));
    await waitFor(() => expect(controls.queryByText("Paused")).toBeNull());
  });

  it("should return to live when the channel of the view changes", async () => {
    const { key: channel } = await createCameraChannel();
    const { key: other } = await createCameraChannel();
    const { key } = await renderVideo(Content, { video: { channel } });
    fireEvent.click(await screen.findByRole("button", PAUSE));
    expect(await screen.findByText("Paused")).toBeTruthy();
    await act(
      async () =>
        await client.videos.dispatch(
          key,
          video.set({ path: ["channel"], value: other }),
        ),
    );
    expect(await screen.findByText("Waiting for a keyframe")).toBeTruthy();
    expect(screen.queryByText("Paused")).toBeNull();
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
