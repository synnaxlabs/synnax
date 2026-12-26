// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeRange, TimeSpan, TimeStamp, VideoCodec } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { telem } from "@/telem/aether";
import { renderAether } from "@/testutil/internal";
import { streamVideo, video, VideoFactory } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";
import { canvasTest } from "@/vis/render/testutil";
import { staleness } from "@/vis/staleness/aether";

const REGION = box.construct({ x: 100, y: 50 }, { width: 400, height: 400 });
const STRIP = box.construct({ x: 100, y: 450 }, { width: 400, height: 30 });
const STRIP_KEY = /-strip$/;

describe("video/aether/Video", () => {
  let source: videoTest.TestVideoSource;
  let player: videoTest.TestVideoPlayer;
  let recorder: ReturnType<typeof canvasTest.record>;
  beforeEach(() => {
    source = new videoTest.TestVideoSource();
    player = new videoTest.TestVideoPlayer();
    recorder = canvasTest.record();
  });

  const mount = ({
    factories,
    ...state
  }: Record<string, unknown> & { factories?: telem.Factory[] } = {}) =>
    renderAether(video.Video, {
      state: {
        region: REGION,
        strip: STRIP,
        telem: source.spec,
        recording: player.spec,
        ...state,
      },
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
    // The strip draws under a key of its own.
    const request = recorder.loopCalls.findLast(
      ({ args: [r] }) => !STRIP_KEY.test(r.key),
    );
    request?.args[0].render([]);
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
    h.component.pause();
    expect(source.held).toBe(true);
    expect(h.state.pictureTime).toBe(secondOf(end));
    h.component.play();
    expect(source.held).toBe(false);
    expect(h.state.pictureTime).toBe("");
  });

  it("should report that it is empty when a paused source loses its picture", () => {
    const h = mount();
    show(100, 100);
    h.component.pause();
    source.setValue(null);
    expect(h.state.empty).toBe(true);
  });

  it("should not dim a picture that a person paused", () => {
    const h = mount();
    show(100, 100, TimeStamp.now().sub(TimeSpan.minutes(1)));
    h.component.pause();
    expect(alpha()).toBeUndefined();
  });

  it("should hold its source and leave the canvas while hidden", () => {
    const h = mount();
    show(100, 100);
    const remove = vi.spyOn(recorder.loop, "remove");
    h.setState((s) => ({ ...s, visible: false }));
    expect(source.held).toBe(true);
    expect(remove).toHaveBeenCalledTimes(2);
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

  describe("playback", () => {
    const now = TimeStamp.now();
    const recorded = [
      new TimeRange(now.sub(TimeSpan.minutes(5)), now.sub(TimeSpan.minutes(1))),
    ];
    const at = now.sub(TimeSpan.minutes(3)).truncate(TimeSpan.SECOND);
    const STALENESS = TimeSpan.seconds(2).nanoseconds;

    const mountRecorded = (state: Record<string, unknown> = {}) => {
      player.recorded = recorded;
      const h = mount({ stalenessTimeout: STALENESS, ...state });
      show(1600, 800);
      return h;
    };

    const stripCalls = () =>
      recorder.loopCalls.filter(({ args: [r] }) => STRIP_KEY.test(r.key));

    it("should tell main whether the channel holds video", () => {
      const h = mount();
      expect(h.state.playback.recorded).toBe(false);
      player.recorded = recorded;
      player.setValue(null);
      expect(h.state.playback.recorded).toBe(true);
    });

    it("should clear the strip once the channel holds no video", () => {
      const h = mountRecorded();
      expect(stripCalls().length).toBeGreaterThan(0);
      const strips = () =>
        recorder.removeCalls.filter((key) => STRIP_KEY.test(key)).length;
      const before = strips();
      player.recorded = [];
      player.setValue(null);
      expect(h.state.playback.recorded).toBe(false);
      expect(strips()).toBeGreaterThan(before);
    });

    it("should keep the live picture until a seek lands", () => {
      const h = mountRecorded();
      player.seek(at);
      expect(drawn()).toEqual({ x: 100, y: 150, width: 400, height: 200 });
      player.land(videoTest.picture(500, 1000), at);
      expect(drawn()).toEqual({ x: 200, y: 50, width: 200, height: 400 });
      expect(h.state.playback).toMatchObject({
        live: false,
        playing: true,
        gap: false,
      });
    });

    it("should hold the live source during playback, and both while hidden", () => {
      const h = mountRecorded();
      expect([source.held, player.held]).toEqual([false, false]);
      player.seek(at);
      expect([source.held, player.held]).toEqual([true, false]);
      h.setState((s) => ({ ...s, visible: false }));
      expect([source.held, player.held]).toEqual([true, true]);
      h.setState((s) => ({ ...s, visible: true }));
      h.component.live();
      expect([source.held, player.held]).toEqual([false, false]);
    });

    it("should pause just after the live picture, so a seek finds it", () => {
      const h = mountRecorded();
      const hold = vi.spyOn(player, "hold");
      const { end } = source;
      h.component.pause();
      const [time] = hold.mock.calls[0];
      expect(time.span(end!).valueOf()).toBe(TimeSpan.MICROSECOND.valueOf());
    });

    it("should give the second while it plays, and the picture's time paused", () => {
      const h = mountRecorded();
      player.seek(at.add(TimeSpan.milliseconds(700)));
      player.land(videoTest.picture(10, 10), at.add(TimeSpan.milliseconds(650)));
      expect(h.state.playback.time).toBe(at.toString("time", "local"));
      h.component.pause();
      const exact = at.add(TimeSpan.milliseconds(650)).toString("preciseTime", "local");
      expect(h.state.playback.time).toBe(exact);
    });

    it("should not update main for each picture that plays", () => {
      const h = mountRecorded();
      player.seek(at);
      player.land(videoTest.picture(10, 10), at);
      const setState = vi.spyOn(h.component, "setState");
      for (let i = 1; i < 30; i++) {
        const time = at.add(TimeSpan.milliseconds(i * 33));
        player.position = time;
        player.land(videoTest.picture(10, 10), time);
      }
      expect(setState).not.toHaveBeenCalled();
    });

    it("should draw a picture again only when it changes, or dims", () => {
      mountRecorded();
      player.seek(at);
      const picture = videoTest.picture(10, 10);
      player.land(picture, at);
      draws();
      const requests = (seconds: number): number => {
        recorder.clear();
        player.position = at.add(TimeSpan.seconds(seconds));
        player.setValue(picture);
        expect(stripCalls()).toHaveLength(1);
        return recorder.loopCalls.length - 1;
      };
      expect([requests(0.5), requests(1)]).toEqual([0, 0]);
      expect(requests(3)).toBe(1);
      draws();
      expect(requests(4)).toBe(0);
      recorder.clear();
      player.land(videoTest.picture(10, 10), at);
      expect(recorder.loopCalls).toHaveLength(2);
    });

    it("should dim the last picture and give its age in a gap", () => {
      const h = mountRecorded();
      player.seek(at);
      h.component.pause();
      player.land(videoTest.picture(10, 10), at.sub(TimeSpan.seconds(14)));
      expect(h.state.playback).toMatchObject({
        gap: true,
        age: "14s",
        time: at.toString("preciseTime", "local"),
      });
      expect(alpha()).toBeLessThan(1);
      player.land(videoTest.picture(10, 10), at);
      expect(h.state.playback).toMatchObject({ gap: false, age: "" });
      expect(alpha()).toBeUndefined();
    });

    it("should not show a gap while a seek to recorded video loads", () => {
      const h = mountRecorded();
      player.seek(at);
      player.land(videoTest.picture(10, 10), at);
      player.seek(at.add(TimeSpan.MINUTE));
      expect(h.state.playback.gap).toBe(false);
      expect(alpha()).toBeUndefined();
    });

    it("should show a gap inside a recorded range once the seek lands", () => {
      const h = mountRecorded();
      player.seek(at);
      const picture = videoTest.picture(10, 10);
      player.land(picture, at);
      player.seek(at.add(TimeSpan.seconds(20)));
      expect(h.state.playback.gap).toBe(false);
      player.land(picture, at);
      expect(h.state.playback).toMatchObject({ gap: true, age: "20s" });
      expect(alpha()).toBeLessThan(1);
    });

    it("should stay dim while a drag goes on in a gap", () => {
      const h = mountRecorded();
      const { end } = recorded[0];
      player.seek(end.add(TimeSpan.seconds(20)));
      player.land(videoTest.picture(10, 10), end);
      player.seek(end.add(TimeSpan.seconds(30)));
      expect(h.state.playback).toMatchObject({ gap: true, age: "30s" });
      expect(alpha()).toBeLessThan(1);
    });

    it("should be empty, with no age, before the first recorded picture", () => {
      const h = mountRecorded();
      player.seek(at);
      player.land(null);
      expect(h.state.empty).toBe(true);
      expect(h.state.playback).toMatchObject({ gap: true, age: "" });
    });

    it("should show a gap for a time of a channel with nothing recorded", () => {
      const h = mount();
      player.hold(at);
      player.seek(at);
      expect(h.state.playback.gap).toBe(false);
      player.land(null);
      expect(h.state.empty).toBe(true);
      expect(h.state.playback).toMatchObject({ gap: true, age: "", recorded: false });
    });

    it("should stay empty while a drag goes on before the first picture", () => {
      const h = mountRecorded();
      const before = recorded[0].start.sub(TimeSpan.MINUTE);
      player.seek(before, true);
      player.land(null);
      player.seek(before.sub(TimeSpan.SECOND), true);
      expect(h.state.empty).toBe(true);
      expect(h.state.playback).toMatchObject({ gap: true, age: "" });
    });

    it("should not step without a recording", () => {
      const h = mount();
      show(10, 10);
      const step = vi.spyOn(player, "step");
      h.component.step(-1);
      expect(step).not.toHaveBeenCalled();
      expect(h.state.playback.live).toBe(true);
    });

    it("should pause at the live picture and step from it", () => {
      const h = mountRecorded();
      const step = vi.spyOn(player, "step");
      h.component.step(-1);
      expect(step).toHaveBeenCalledExactlyOnceWith(-1);
      expect(h.state.playback).toMatchObject({ live: false, playing: false });
    });

    it("should return to live when its channel changes", () => {
      const h = mountRecorded();
      h.component.pause();
      expect(h.state.playback.live).toBe(false);
      const next = new videoTest.TestVideoPlayer();
      h.setState((s) => ({ ...s, recording: next.spec }));
      expect(h.state.playback).toMatchObject({ live: true, recorded: false });
      expect(source.held).toBe(false);
    });

    it("should tell main the speed", () => {
      const h = mountRecorded();
      h.component.setSpeed(4);
      expect(h.state.playback.speed).toBe(4);
    });

    describe("strip", () => {
      it("should draw only while the channel holds video", () => {
        mount();
        expect(stripCalls()).toEqual([]);
        player.recorded = recorded;
        player.setValue(null);
        expect(stripCalls().length).toBeGreaterThan(0);
      });

      it("should give main its height, and draw on the upper canvas alone", () => {
        const h = mountRecorded({ strip: box.ZERO });
        const [{ args }] = stripCalls();
        expect(args[0].canvases).toEqual(["upper2d"]);
        args[0].render([]);
        expect(h.state.stripHeight).toBeGreaterThan(0);
      });

      it("should seek to the time under the pointer", () => {
        const h = mountRecorded();
        const seek = vi.spyOn(player, "seek");
        // The strip starts at six minutes that end now.
        h.component.dragStrip(200);
        h.component.releaseStrip(100);
        const ages = seek.mock.calls.map(
          ([time]) => time.span(TimeStamp.now()).minutes,
        );
        expect(ages[0]).toBeCloseTo(3, 1);
        expect(ages[1]).toBeCloseTo(4.5, 1);
        expect(seek.mock.calls.map(([, dragging]) => dragging)).toEqual([true, false]);
      });

      it("should return to live when a drag ends at the right edge", () => {
        const h = mountRecorded();
        h.component.dragStrip(200);
        expect(h.state.playback.live).toBe(false);
        h.component.releaseStrip(399);
        expect(h.state.playback.live).toBe(true);
      });

      it("should stay live on a press at the right edge", () => {
        const h = mountRecorded();
        const seek = vi.spyOn(player, "seek");
        h.component.dragStrip(399);
        h.component.releaseStrip(399);
        expect(seek).not.toHaveBeenCalled();
        expect(h.state.playback.live).toBe(true);
      });

      it("should zoom with the wheel, and pan with a sideways scroll", () => {
        const h = mountRecorded();
        const seek = vi.spyOn(player, "seek");
        const ageAt = (x: number): number => {
          h.component.dragStrip(x);
          return seek.mock.lastCall![0].span(TimeStamp.now()).minutes;
        };
        h.component.wheelStrip(200, 0, -500);
        expect(ageAt(200)).toBeCloseTo(3, 1);
        expect(ageAt(0)).toBeLessThan(5);
        h.component.wheelStrip(200, 0, 500);
        h.component.wheelStrip(200, -200, 0);
        expect(ageAt(200)).toBeCloseTo(6, 1);
      });

      describe("range", () => {
        const range = new TimeRange(
          now.sub(TimeSpan.minutes(200)),
          now.sub(TimeSpan.minutes(100)),
        );

        // The minutes since the times at both ends of the strip.
        const ends = (h: ReturnType<typeof mount>): number[] => {
          const seek = vi.spyOn(player, "seek");
          return [0, 400].map((x) => {
            h.component.releaseStrip(x);
            return Math.round(seek.mock.lastCall![0].span(now).minutes);
          });
        };

        it("should span the range at first, and keep a zoom", () => {
          const h = mountRecorded({ range });
          expect(ends(h)).toEqual([203, 97]);
          h.component.wheelStrip(0, 0, -500);
          const [, end] = ends(h);
          expect(end).toBeGreaterThan(97);
          h.setState((s) => ({ ...s, visible: true }));
          expect(ends(h)).toEqual([203, end]);
        });

        it("should move to another range, and to now without one", () => {
          const h = mountRecorded({ range });
          const next = new TimeRange(range.start, now.sub(TimeSpan.minutes(150)));
          h.setState((s) => ({ ...s, range: next }));
          expect(ends(h)).toEqual([202, 149]);
          h.setState((s) => ({ ...s, range: undefined }));
          h.component.releaseStrip(400);
          expect(h.state.playback.live).toBe(true);
        });

        it("should follow now again once the view returns to live", () => {
          const h = mountRecorded({ range });
          h.component.releaseStrip(200);
          h.component.live();
          const seek = vi.spyOn(player, "seek");
          h.component.releaseStrip(400);
          expect(seek).not.toHaveBeenCalled();
          expect(h.state.playback.live).toBe(true);
        });
      });

      it("should draw again when the pointer moves over it", () => {
        const h = mountRecorded();
        recorder.clear();
        h.component.hoverStrip(50);
        expect(stripCalls()).toHaveLength(1);
        expect(recorder.loopCalls).toHaveLength(1);
      });

      describe("while nothing else changes", () => {
        beforeEach(() => vi.useFakeTimers());
        afterEach(() => vi.useRealTimers());

        it("should draw again as now moves on, until the view hides", () => {
          const h = mountRecorded();
          stripCalls()[0].args[0].render([]);
          recorder.clear();
          vi.advanceTimersByTime(1100);
          expect(stripCalls()).toHaveLength(1);
          stripCalls()[0].args[0].render([]);
          h.setState((s) => ({ ...s, visible: false }));
          recorder.clear();
          vi.advanceTimersByTime(5000);
          expect(recorder.loopCalls).toEqual([]);
        });
      });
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
    expect(recorder.removeCalls).toHaveLength(2);
    source.setValue(null);
    recorder.restore2D();
    expect(recorder.loopCalls).toEqual([]);
  });
});
