// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeSpan, TimeStamp, VideoCodec } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { telem } from "@/telem/aether";
import { renderAether } from "@/testutil/internal";
import { streamVideo, video, VideoFactory } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { staleness } from "@/vis/staleness/aether";

const REGION = box.construct({ x: 100, y: 50 }, { width: 400, height: 400 });

describe("video/aether/Video", () => {
  let source: videoTest.TestVideoSource;
  let recorder: ReturnType<typeof canvasTest.record>;
  beforeEach(() => {
    source = new videoTest.TestVideoSource();
    recorder = canvasTest.record();
  });

  const mount = ({
    factories,
    ...state
  }: Record<string, unknown> & { factories?: telem.Factory[] } = {}) =>
    renderAether(video.Video, {
      state: { region: REGION, telem: source.spec, ...state },
      render: recorder,
      telem: { factories },
    });

  const show = (width: number, height: number, end = TimeStamp.now()): void => {
    source.end = end;
    source.setValue(videoTest.picture(width, height));
  };

  // The time that the view gives main, to the second.
  const secondOf = (time: TimeStamp): string =>
    String(time.truncate(TimeSpan.SECOND).valueOf());

  const draws = () => {
    recorder.lower2d.calls.length = 0;
    recorder.renderLast(video.Video.TYPE);
    return recorder.lower2d.calls;
  };

  const drawn = () => {
    const call = draws().find(({ op }) => op === "drawImage");
    const [x, y, width, height] = (call?.args.slice(1) ?? []) as number[];
    return { x, y, width, height };
  };

  const alpha = () =>
    draws().find(({ op }) => op === "set:globalAlpha")?.args[0] as number | undefined;

  it("should report that it is empty until the first picture", () => {
    const h = mount();
    expect(h.state.empty).toBe(true);
    show(1920, 1080);
    expect(h.state.empty).toBe(false);
  });

  describe.each([
    ["wider than its region", 1600, 800, { x: 100, y: 150, width: 400, height: 200 }],
    ["taller than its region", 500, 1000, { x: 200, y: 50, width: 200, height: 400 }],
  ])("a picture %s", (_, width, height, expected) => {
    it("should show whole, centered, at its own ratio", () => {
      mount();
      show(width, height);
      expect(drawn()).toEqual(expected);
    });
  });

  it("should dim a stale picture and give its time", () => {
    const h = mount({ stalenessTimeout: TimeSpan.seconds(2).nanoseconds });
    const old = TimeStamp.now().sub(TimeSpan.minutes(1));
    show(100, 100, old);
    expect(h.state.stale).toBe(true);
    expect(h.state.pictureTime).toBe(secondOf(old));
    expect(alpha()).toBeLessThan(1);
    show(100, 100);
    expect(h.state.stale).toBe(false);
    expect(h.state.pictureTime).toBe("");
    expect(alpha()).toBeUndefined();
  });

  it("should not update main for each picture of a stream that is late", () => {
    const h = mount({ stalenessTimeout: TimeSpan.seconds(2).nanoseconds });
    const old = TimeStamp.now().sub(TimeSpan.minutes(1)).truncate(TimeSpan.SECOND);
    show(100, 100, old);
    const setState = vi.spyOn(h.component, "setState");
    for (let i = 1; i < 30; i++) show(100, 100, old.add(TimeSpan.milliseconds(i * 33)));
    expect(setState).not.toHaveBeenCalled();
    show(100, 100, old.add(TimeSpan.SECOND));
    expect(setState).toHaveBeenCalledOnce();
  });

  it("should hold its source and give the time of its picture while paused", () => {
    const h = mount();
    const end = TimeStamp.now();
    show(100, 100, end);
    h.setState((s) => ({ ...s, paused: true }));
    expect(source.held).toBe(true);
    expect(h.state.pictureTime).toBe(secondOf(end));
    h.setState((s) => ({ ...s, paused: false }));
    expect(source.held).toBe(false);
    expect(h.state.pictureTime).toBe("");
  });

  it("should report that it is empty when a paused source loses its picture", () => {
    const h = mount();
    show(100, 100);
    h.setState((s) => ({ ...s, paused: true }));
    source.setValue(null);
    expect(h.state.empty).toBe(true);
  });

  it("should not dim a picture that a person paused", () => {
    const h = mount();
    show(100, 100, TimeStamp.now().sub(TimeSpan.minutes(1)));
    h.setState((s) => ({ ...s, paused: true }));
    expect(alpha()).toBeUndefined();
  });

  it("should hold its source and leave the canvas while hidden", () => {
    const h = mount();
    show(100, 100);
    const remove = vi.spyOn(recorder.loop, "remove");
    h.setState((s) => ({ ...s, visible: false }));
    expect(source.held).toBe(true);
    expect(remove).toHaveBeenCalledOnce();
  });

  it("should report a codec that this machine does not play", () => {
    const h = mount();
    source.unsupported = VideoCodec.h265;
    source.setValue(null);
    expect(h.state.unsupported).toBe(VideoCodec.h265);
    source.unsupported = undefined;
    show(100, 100);
    expect(h.state.unsupported).toBeUndefined();
  });

  describe("draw requests", () => {
    it("should ask for one draw for each picture, however often it updates", () => {
      const h = mount();
      h.setState((s) => ({ ...s }));
      recorder.clear();
      show(100, 100);
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should ask for no draw while hidden", () => {
      const h = mount({ visible: false });
      show(100, 100);
      recorder.restore2D();
      expect(h.state.empty).toBe(false);
      expect(recorder.loopCalls).toEqual([]);
    });

    it("should ask for a draw after the 2D canvases are restored", () => {
      mount();
      recorder.clear();
      recorder.restore2D();
      expect(recorder.loopCalls).toHaveLength(1);
    });

    it("should draw only in its region", () => {
      mount();
      show(100, 100);
      recorder.renderLast(video.Video.TYPE);
      expect(recorder.scissorCalls).toMatchObject([
        { region: REGION, canvases: ["lower2d"] },
      ]);
    });
  });

  describe("when the pictures stop", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("should dim the last picture and give its time", () => {
      const h = mount({ stalenessTimeout: TimeSpan.seconds(2).nanoseconds });
      const end = TimeStamp.now();
      show(100, 100, end);
      recorder.clear();
      vi.advanceTimersByTime(1500);
      expect(h.state.stale).toBe(false);
      vi.advanceTimersByTime(1000);
      expect(h.state.pictureTime).toBe(secondOf(end));
      expect(recorder.loopCalls).toHaveLength(1);
      expect(alpha()).toBeLessThan(1);
    });
  });

  it("should post the statuses of its source", () => {
    const h = mount({
      telem: streamVideo({ channel: 1 }),
      factories: [new VideoFactory(null)],
    });
    expect(h.providers.status?.state.statuses.map((s) => s.message)).toEqual([
      "Core disconnected",
    ]);
  });

  it("should release its source and leave the canvas when it is deleted", () => {
    const register = vi.spyOn(staleness.Provider.prototype, "register");
    const h = mount();
    const unregister = vi.spyOn(register.mock.results[0].value, "cleanup");
    register.mockRestore();
    show(100, 100);
    const cleanup = vi.spyOn(source, "cleanup");
    recorder.clear();
    h.unmount();
    expect(cleanup).toHaveBeenCalledOnce();
    expect(unregister).toHaveBeenCalledOnce();
    expect(recorder.removeCalls).toHaveLength(1);
    source.setValue(null);
    recorder.restore2D();
    expect(recorder.loopCalls).toEqual([]);
  });
});
