// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { TimeSpan, TimeStamp, VideoCodec } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { type FC, type PropsWithChildren, type ReactElement, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper, stubResizeObserver } from "@/testutil";
import { Video } from "@/video";
import { video, VideoFactory } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";

const BINDINGS: Record<string, string[]> = {
  [Video.PAUSE_COMMAND]: ["H"],
  [Shortcut.UNDO_COMMAND]: ["U"],
  [Shortcut.REDO_COMMAND]: ["R"],
};

describe("Video.Base", () => {
  stubResizeObserver();
  let source: videoTest.TestVideoSource;
  beforeEach(() => {
    source = new videoTest.TestVideoSource();
    // jsdom has no video decoder.
    vi.stubGlobal("VideoDecoder", class {});
  });
  afterEach(() => vi.unstubAllGlobals());

  const mount = async (
    props: Video.BaseProps = {},
    connectionStatus?: connection.Status,
  ) => {
    const SynnaxWrapper = createSynnaxWrapper({
      client: null,
      connectionStatus,
      additionalRegistry: video.REGISTRY,
      renderContext: canvasTest.record(),
      telemFactories: [new telemTest.TestFactory(), new VideoFactory(null)],
    });
    const Wrapper: FC<PropsWithChildren> = ({ children }) => (
      <SynnaxWrapper>
        <Shortcut.Provider bindings={BINDINGS} os="Linux">
          {children}
        </Shortcut.Provider>
      </SynnaxWrapper>
    );
    const Host = (): ReactElement => {
      const [paused, setPaused] = useState(false);
      return (
        <Video.Base
          telem={source.spec}
          paused={paused}
          onPausedChange={setPaused}
          {...props}
        >
          <Video.Sign />
        </Video.Base>
      );
    };
    render(<Host />, { wrapper: Wrapper });
    await screen.findByRole("figure");
  };

  const show = async (age: TimeSpan = TimeSpan.ZERO): Promise<void> =>
    await act(async () => {
      source.end = TimeStamp.now().sub(age);
      source.setValue(videoTest.picture(100, 100));
    });

  const press = (key: string): void => {
    fireEvent.keyDown(document.body, { key, code: `Key${key.toUpperCase()}` });
    fireEvent.keyUp(document.body, { key, code: `Key${key.toUpperCase()}` });
  };

  it("should say what it waits for, then that the picture is live", async () => {
    await mount();
    expect(await screen.findByText("Waiting for a keyframe")).toBeTruthy();
    expect(screen.queryByText("Live")).toBeNull();
    await show();
    expect(await screen.findByText("Live")).toBeTruthy();
    expect(screen.queryByText("Waiting for a keyframe")).toBeNull();
  });

  it("should say how long no picture has come", async () => {
    await mount();
    await show(TimeSpan.minutes(3));
    expect(await screen.findByText(/^No new picture for 3min( \d+s)?$/)).toBeTruthy();
    expect(screen.queryByText("Live")).toBeNull();
  });

  it("should stop calling a picture live after two seconds", async () => {
    await mount();
    await show(TimeSpan.seconds(3));
    // The default of a channel is five seconds.
    const sign = await screen.findByText(/^No new picture/, {}, { timeout: 1000 });
    expect(sign).toBeTruthy();
  });

  it("should remove the clock skew from the age", async () => {
    const clockSkew = TimeSpan.minutes(10);
    const { details } = connection.DEFAULT_STATUS;
    const status: connection.Status = {
      ...connection.DEFAULT_STATUS,
      variant: "success",
      details: { ...details, clockSkew },
    };
    await mount({ paused: true }, status);
    await show(TimeSpan.minutes(10).add(TimeSpan.hours(2)));
    expect(await screen.findByText("Paused, 2h ago")).toBeTruthy();
  });

  it("should hold its source while it is not visible", async () => {
    await mount({ visible: false });
    expect(source.held).toBe(true);
  });

  it("should undo and redo with their keys", async () => {
    const undoRedo = { undo: vi.fn(), redo: vi.fn(), canUndo: true, canRedo: true };
    await mount({ undoRedo });
    press("u");
    expect(undoRedo.undo).toHaveBeenCalledOnce();
    press("r");
    expect(undoRedo.redo).toHaveBeenCalledOnce();
  });

  it("should pause and return to live with its command", async () => {
    await mount();
    await show();
    press("h");
    expect(await screen.findByText(/^Paused, .* ago$/)).toBeTruthy();
    expect(source.held).toBe(true);
    press("h");
    expect(await screen.findByText("Live")).toBeTruthy();
    expect(source.held).toBe(false);
  });

  it("should not say that a view with no picture waits while it is paused", async () => {
    await mount({ paused: true });
    expect(await screen.findByText("Paused")).toBeTruthy();
    expect(screen.queryByText("Waiting for a keyframe")).toBeNull();
  });

  it("should name a codec that does not play here", async () => {
    await mount();
    await act(async () => {
      source.unsupported = VideoCodec.h265;
      source.setValue(null);
    });
    expect(await screen.findByText("This computer does not play H.265")).toBeTruthy();
    expect(screen.getByText("Set the camera to H.264 if it offers it.")).toBeTruthy();
  });

  it("should show the caller's content while it has no picture", async () => {
    await mount({ emptyContent: <p>No channel</p> });
    expect(await screen.findByText("No channel")).toBeTruthy();
    await show();
    expect(screen.queryByText("No channel")).toBeNull();
  });

  describe("without a video decoder", () => {
    beforeEach(() => vi.stubGlobal("VideoDecoder", undefined));

    it("should ask for a secure connection when the page has none", async () => {
      vi.stubGlobal("isSecureContext", false);
      const value = vi.spyOn(source, "value");
      await mount();
      expect(value).not.toHaveBeenCalled();
      expect(await screen.findByText("Video needs a secure connection")).toBeTruthy();
    });

    it("should name the browser when the page is secure", async () => {
      vi.stubGlobal("isSecureContext", true);
      await mount();
      expect(await screen.findByText("This browser does not play video")).toBeTruthy();
    });
  });
});
