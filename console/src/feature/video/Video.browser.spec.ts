// Copyright 2027 Synnax Labs, Inc.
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
const LIVE = { name: "Live" };
const STEP_BACK = { name: "Step back one frame" };
const STEP_FORWARD = { name: "Step forward one frame" };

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
    await renderVideo(Content, { video: { channel }, worker: "live" });
    const controls = within(await screen.findByRole("toolbar"));
    fireEvent.click(await controls.findByRole("button", PAUSE));
    expect(await controls.findByText("Paused")).toBeTruthy();
    fireEvent.click(controls.getByRole("button", PAUSE));
    await waitFor(() => expect(controls.queryByText("Paused")).toBeNull());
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

  describe("with a recording", () => {
    const open = async (width?: number, worker: "recorded" | "gap" = "recorded") => {
      const { key: channel } = await createCameraChannel();
      await renderVideo(Content, { video: { channel }, worker, width });
      return within(await screen.findByRole("toolbar"));
    };

    const pause = async (controls: Awaited<ReturnType<typeof open>>) => {
      fireEvent.click(await controls.findByRole("button", PAUSE));
      await controls.findByRole("button", LIVE);
    };

    it("should offer to return to live only while it is not live", async () => {
      const controls = await open();
      await controls.findByRole("button", STEP_BACK);
      expect(controls.queryByRole("button", LIVE)).toBeNull();
      await pause(controls);
      fireEvent.click(controls.getByRole("button", LIVE));
      await waitFor(() => expect(controls.queryByRole("button", LIVE)).toBeNull());
    });

    it("should play on from a pause, not return to live", async () => {
      const controls = await open();
      await pause(controls);
      const toggle = controls.getByRole("button", PAUSE);
      expect(toggle.getAttribute("aria-pressed")).toBe("true");
      fireEvent.click(toggle);
      await waitFor(() => expect(toggle.getAttribute("aria-pressed")).toBe("false"));
      expect(controls.getByRole("button", LIVE)).toBeTruthy();
    });

    it("should step back from live, and forward only after that", async () => {
      const controls = await open();
      const back = await controls.findByRole("button", STEP_BACK);
      const forward = controls.getByRole("button", STEP_FORWARD);
      expect(forward.ariaDisabled).toBe("true");
      fireEvent.click(back);
      await waitFor(() => expect(forward.ariaDisabled).toBeNull());
    });

    it("should go through the speeds, and start again after the last", async () => {
      const controls = await open();
      await pause(controls);
      const speed = controls.getByRole("button", { name: "Playback speed" });
      const shown = [speed.textContent];
      while (shown.length < 7) {
        const last = shown.at(-1);
        fireEvent.click(speed);
        await waitFor(() => expect(speed.textContent).not.toBe(last));
        shown.push(speed.textContent);
      }
      expect(shown).toEqual(["1×", "2×", "4×", "8×", "0.25×", "0.5×", "1×"]);
    });

    it("should keep only Live and pause in a narrow tile", async () => {
      const controls = await open(400);
      await pause(controls);
      const names = controls.getAllByRole("button").map((b) => b.ariaLabel);
      expect(names).toEqual([null, "Pause video"]);
    });

    it("should keep the whole time in a narrow tile, and cut the note", async () => {
      const controls = await open(400, "gap");
      await pause(controls);
      const time = await controls.findByText("Dec 24 18:33:34.003");
      const note = controls.getByText(/^Not recorded/);
      const bar = screen.getByRole("toolbar").getBoundingClientRect();
      const tile = screen.getByRole("figure").getBoundingClientRect();
      expect(bar.left - tile.left).toBeCloseTo(tile.right - bar.right);
      expect(time.getBoundingClientRect().left).toBeGreaterThan(bar.left);
      expect(time.scrollWidth).toBe(time.offsetWidth);
      expect(note.scrollWidth).toBeGreaterThan(note.offsetWidth);
    });

    it("should keep the controls on one line in a narrow tile", async () => {
      const controls = await open(200, "gap");
      await pause(controls);
      const middles = Array.from(screen.getByRole("toolbar").children, (el) =>
        el.getBoundingClientRect(),
      )
        .filter(({ width }) => width > 0)
        .map(({ top, height }) => top + height / 2);
      expect(middles.length).toBeGreaterThan(2);
      middles.forEach((middle) => expect(middle).toBeCloseTo(middles[0]));
    });

    it("should cut the time before it covers a button", async () => {
      const controls = await open(200, "gap");
      await pause(controls);
      const time = await controls.findByText("Dec 24 18:33:34.003");
      const live = controls.getByRole("button", LIVE).getBoundingClientRect();
      expect(time.getBoundingClientRect().right).toBeLessThan(live.left);
      expect(getComputedStyle(time).textOverflow).toBe("ellipsis");
    });
  });
});
