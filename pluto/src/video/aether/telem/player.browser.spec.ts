// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AccessDeniedError, type status } from "@synnaxlabs/client";
import { SyntheticCamera, SyntheticCore } from "@synnaxlabs/client/testutil";
import {
  encodeVideoSample,
  Rate,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
  VideoCodec,
  type VideoSample,
} from "@synnaxlabs/x";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { PlayVideo } from "@/video/aether";
import { videoTest } from "@/video/aether/testutil";

const { H264, H265, LONG, SMALL } = videoTest;
const START = TimeStamp.seconds(1_000_000);
const NOW = START.add(TimeSpan.HOUR);
const FRAME = TimeSpan.milliseconds(100);

// Two groups of four pictures, red then blue, count times.
const film = (count: number = 1): Uint8Array<ArrayBuffer>[] =>
  Array.from({ length: count }, () => H264).flatMap((s) => encode(...s));

const encode = (...samples: VideoSample[]): Uint8Array<ArrayBuffer>[] =>
  samples.map(encodeVideoSample);

describe("PlayVideo", () => {
  let core: SyntheticCore;
  let camera: SyntheticCamera;
  let client: ReturnType<typeof telemTest.createClient>;
  let player: PlayVideo;
  let statuses: status.Crude[];

  beforeEach(() => {
    core = new SyntheticCore({ rate: Rate.hz(1), start: NOW, now: NOW });
    camera = new SyntheticCamera();
    client = {
      ...telemTest.createClient(core),
      feed: camera.openFeed(core),
      timesWithData: async (tr) =>
        await Promise.resolve(camera.timeRanges(new TimeRange(tr))),
    };
    statuses = [];
    player = new PlayVideo(
      client,
      { channel: camera.key },
      { onStatusChange: (...added) => statuses.push(...added) },
    );
  });

  afterEach(async () => {
    player.cleanup();
    await client.feed.close();
  });

  // The time of the picture that shows, in frames of 100 ms after the start.
  const shown = (): number | null => {
    const { end } = player.value();
    return end == null ? null : Number(START.span(end).valueOf()) / 1e8;
  };

  const at = (frames: number): TimeStamp => START.add(FRAME.mult(frames));

  const color = (): string | null => {
    const { data } = player.value();
    return data && videoTest.colorOf(data);
  };

  // Records the film from the start, and waits for its time ranges.
  const record = async (count = 1): Promise<void> => {
    camera.record(START, film(count));
    await load();
  };

  const load = async (): Promise<void> => {
    player.value();
    await expect.poll(() => player.recorded).toEqual(camera.timeRanges());
  };

  // Moves to the frame, paused.
  const goTo = async (frames: number): Promise<void> => {
    player.pauseAt(at(frames));
    player.seek(at(frames));
    await expect.poll(() => player.seeking).toBe(false);
  };

  // The time of each picture that shows, in order.
  const watch = (): number[] => {
    const seen: number[] = [];
    player.onChange(() => {
      const t = shown();
      if (t != null && t !== seen.at(-1)) seen.push(t);
    });
    return seen;
  };

  // Each change of whether a seek is yet to land.
  const watchSeeking = (): boolean[] => {
    const seen: boolean[] = [];
    player.onChange(() => {
      if (player.seeking !== seen.at(-1)) seen.push(player.seeking);
    });
    return seen;
  };

  describe("start", () => {
    const open = (frames: number): PlayVideo => {
      player.cleanup();
      player = new PlayVideo(
        client,
        { channel: camera.key, start: at(frames) },
        { onStatusChange: (...added) => statuses.push(...added) },
      );
      return player;
    };

    it("should open at the picture of its start, paused", async () => {
      camera.record(START, film());
      open(5.5);
      expect(player.position).toEqual(at(5.5));
      expect(player.value()).toEqual({ data: null, status: telem.LOADING_STATUS });
      await expect.poll(shown).toBe(5);
      expect(player.playing).toBe(false);
      expect(player.position).toEqual(at(5.5));
    });

    it("should play on from its start", async () => {
      camera.record(START, film());
      open(3);
      await expect.poll(shown).toBe(3);
      const seen = watch();
      player.play();
      await expect.poll(() => seen.at(-1)).toBe(7);
      expect(Math.min(...seen)).toBe(3);
    });

    it("should not look for its picture until the view shows", async () => {
      camera.record(START, film());
      open(5);
      player.setHeld(true);
      player.value();
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(shown()).toBeNull();
      player.setHeld(false);
      await expect.poll(shown).toBe(5);
    });

    it("should leave its start for live, and open there again after a cleanup", async () => {
      camera.record(START, film());
      open(2);
      await expect.poll(shown).toBe(2);
      player.live();
      expect(player.position).toBeNull();
      player.cleanup();
      expect(player.position).toEqual(at(2));
      await expect.poll(shown).toBe(2);
    });

    it("should read nothing more once it closes before its picture lands", async () => {
      camera.record(START, film());
      const subscribe = vi.spyOn(client.feed, "subscribe");
      open(5);
      player.value();
      player.cleanup();
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(subscribe).toHaveBeenCalledOnce();
    });

    it("should play on from its picture before it knows what is recorded", async () => {
      camera.record(START, film());
      client.timesWithData = async () => await new Promise(() => {});
      open(3);
      await expect.poll(shown).toBe(3);
      player.play();
      expect(player.playing).toBe(true);
      await expect.poll(shown).toBe(7);
    });

    it("should show no picture at a start with none before it", async () => {
      camera.record(at(50), film());
      open(10);
      player.value();
      await expect.poll(() => player.seeking).toBe(false);
      expect(player.value()).toMatchObject({
        data: null,
        status: telem.SUCCESS_STATUS,
      });
      expect(player.position).toEqual(at(10));
    });

    it("should show the newest picture at a start after now", async () => {
      camera.record(START, film());
      player.cleanup();
      player = new PlayVideo(client, {
        channel: camera.key,
        start: NOW.add(TimeSpan.HOUR),
      });
      await expect.poll(shown).toBe(7);
    });
  });

  describe("seek", () => {
    it("should show the exact picture at a time, or the last one before it", async () => {
      await record();
      await goTo(2);
      expect(shown()).toBe(2);
      expect(color()).toBe("red");
      player.seek(at(5.7));
      await expect.poll(shown).toBe(5);
      expect(color()).toBe("blue");
      expect(player.position).toEqual(at(5.7));
      expect(statuses).toEqual([]);
    });

    it("should load until the first seek lands", async () => {
      await record();
      expect(player.value()).toEqual({ data: null, status: telem.LOADING_STATUS });
      player.seek(at(3));
      expect(player.value().status.variant).toBe("loading");
      await expect.poll(shown).toBe(3);
    });

    it("should show keyframes during a drag, and the exact picture once it rests", async () => {
      await record();
      const seen: (number | null)[] = [];
      player.onChange(() => seen.push(shown()));
      player.pauseAt(at(7));
      player.seek(at(7), true);
      await expect.poll(shown).toBe(7);
      expect(seen).toContain(4);
      expect(seen.indexOf(4)).toBeLessThan(seen.indexOf(7));
    });

    it("should end a drag at its newest time", async () => {
      await record();
      player.pauseAt(at(0));
      for (const t of [1, 6, 2, 7]) player.seek(at(t), true);
      player.seek(at(3));
      await expect.poll(shown).toBe(3);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(shown()).toBe(3);
    });

    it("should seek until the newest target lands", async () => {
      await record(4);
      await goTo(2);
      const landed: (number | null)[] = [];
      player.onChange(() => {
        if (!player.seeking) landed.push(shown());
      });
      player.seek(at(12), true);
      player.seek(at(21), true);
      player.seek(at(30));
      expect(player.seeking).toBe(true);
      await expect.poll(() => player.seeking).toBe(false);
      expect(new Set(landed)).toEqual(new Set([30]));
    });

    it("should land on the picture that already shows", async () => {
      await record();
      await goTo(4);
      const seeking = watchSeeking();
      player.seek(at(4.5));
      await expect.poll(() => seeking).toEqual([true, false]);
      player.seek(at(4.2), true);
      await expect.poll(() => seeking).toEqual([true, false, true, false]);
      expect(shown()).toBe(4);
    });

    it("should land on nothing before the first picture, from a paused live view", async () => {
      await record();
      player.pauseAt(at(7));
      const seeking = watchSeeking();
      player.seek(START.sub(TimeSpan.SECOND));
      await expect.poll(() => seeking).toEqual([true, false]);
      expect(player.value()).toMatchObject({
        data: null,
        status: telem.SUCCESS_STATUS,
      });
    });

    it("should keep the last picture in a gap, at the time of the gap", async () => {
      await record();
      camera.record(at(1000), film());
      await goTo(500);
      expect(shown()).toBe(7);
      expect(player.position).toEqual(at(500));
    });

    it("should show nothing before the first picture", async () => {
      await record();
      await goTo(4);
      player.seek(START.sub(TimeSpan.SECOND));
      await expect.poll(shown).toBeNull();
      expect(player.value().status.variant).toBe("success");
    });

    it("should not show the picture of a seek from before a return to live", async () => {
      await record();
      const seen = watch();
      const spy = vi.spyOn(VideoDecoder.prototype, "flush");
      spy.mockImplementationOnce(async function (this: VideoDecoder) {
        await this.flush();
        player.live();
        player.seek(at(2));
        player.pause();
      });
      player.pauseAt(at(7));
      player.seek(at(7));
      await expect.poll(shown).toBe(2);
      expect(seen).toEqual([2]);
      spy.mockRestore();
    });

    it("should follow a change of the size", async () => {
      await record();
      camera.record(at(100), encode(...SMALL));
      await goTo(1);
      expect(player.value().data?.displayWidth).toBe(64);
      player.seek(at(101));
      await expect.poll(() => player.value().data?.displayWidth).toBe(32);
      expect(color()).toBe("green");
    });

    it("should follow a change of the codec, or name the one that does not play", async () => {
      await record();
      camera.record(at(100), encode(...H265));
      await goTo(1);
      player.seek(at(105));
      await expect
        .poll(() => shown() === 105 || player.unsupported === VideoCodec.h265)
        .toBe(true);
      if (shown() === 105) expect(color()).toBe("blue");
      player.seek(at(2));
      await expect.poll(shown).toBe(2);
      expect(color()).toBe("red");
      expect(player.unsupported).toBeUndefined();
    });

    it("should show why a picture does not decode, and recover", async () => {
      await record();
      const [keyframe] = H264;
      camera.record(
        at(100),
        encode({ ...keyframe, data: keyframe.data.slice(0, 40).fill(1, 12) }),
      );
      await goTo(1);
      player.seek(at(100));
      await expect.poll(() => player.value().status.variant).toBe("error");
      player.seek(at(5));
      await expect.poll(shown).toBe(5);
      expect(player.value().status.variant).toBe("success");
    });
  });

  describe("a read that fails", () => {
    it("should show why, and go on once the read lands", async () => {
      await record();
      await goTo(1);
      camera.failure = new Error("the disk is gone");
      player.seek(at(700));
      await expect.poll(() => player.value().status.description).toContain("disk");
      expect(shown()).toBe(1);
      camera.failure = null;
      await expect.poll(shown).toBe(7);
      expect(player.value().status.variant).toBe("success");
    });

    it("should seek again after the Core refuses a read", async () => {
      await record();
      await goTo(1);
      camera.failure = new AccessDeniedError("no access");
      player.seek(at(700));
      await expect.poll(() => player.value().status.variant).toBe("error");
      camera.failure = null;
      player.seek(at(5));
      await expect.poll(shown).toBe(5);
      expect(player.value().status.variant).toBe("success");
    });

    it("should end the seek at a step with nowhere to go", async () => {
      await record();
      await goTo(7);
      camera.failure = new AccessDeniedError("no access");
      player.seek(at(700));
      await expect.poll(() => player.value().status.variant).toBe("error");
      expect(player.seeking).toBe(true);
      camera.failure = null;
      player.step(1);
      await expect.poll(() => player.seeking).toBe(false);
      expect(player.value().status.variant).toBe("success");
      expect(shown()).toBe(7);
    });
  });

  describe("step", () => {
    it("should move one picture at a time, over a keyframe", async () => {
      await record();
      await goTo(4);
      player.step(-1);
      await expect.poll(shown).toBe(3);
      expect(color()).toBe("red");
      player.step(1);
      player.step(1);
      await expect.poll(shown).toBe(5);
      expect(color()).toBe("blue");
      expect(player.position).toEqual(at(5));
      expect(player.playing).toBe(false);
    });

    it("should go over a break, both ways", async () => {
      await record();
      camera.record(at(20_000), film());
      await load();
      await goTo(7);
      player.step(1);
      await expect.poll(shown).toBe(20_000);
      player.step(-1);
      await expect.poll(shown).toBe(7);
    });

    it("should stay at the first and the last picture", async () => {
      await record();
      await goTo(0);
      player.step(-1);
      player.step(1);
      await expect.poll(shown).toBe(1);
      await goTo(7);
      player.step(1);
      player.step(-1);
      await expect.poll(shown).toBe(6);
    });

    // A pause is at the time of the live picture, or at the Core's before one arrives.
    it.each([0, 30])("should step from a pause %s ms after a picture", async (ms) => {
      await record();
      const paused = at(5).add(TimeSpan.milliseconds(ms));
      player.pauseAt(paused);
      expect(player.value().status.variant).toBe("loading");
      player.step(-1);
      await expect.poll(shown).toBe(4);
      player.pauseAt(paused);
      player.step(1);
      await expect.poll(shown).toBe(6);
    });

    it("should take the steps that wait in one move", async () => {
      await record(2);
      await goTo(15);
      const seen = watch();
      for (let i = 0; i < 9; i++) player.step(-1);
      await expect.poll(shown).toBe(6);
      expect(seen.length).toBeLessThan(6);
      for (let i = 0; i < 8; i++) player.step(1);
      await expect.poll(shown).toBe(14);
    });
  });

  describe("play", () => {
    // Holds the clock of the player, so that only pollPlay moves it. On a real clock, a
    // late animation frame skips to the newest picture that is due.
    const holdClock = (): void =>
      void vi.useFakeTimers({ toFake: ["requestAnimationFrame", "performance"] });

    // Polls the value, and moves the held clock by the time of one picture before each.
    const pollPlay = <T>(value: () => T) =>
      expect.poll(() => {
        vi.advanceTimersByTime(FRAME.milliseconds);
        return value();
      });

    // Makes each sample take 100 ms to decode, one after the other.
    const slowDecoder = (): void => {
      class SlowDecoder extends VideoDecoder {
        private work = Promise.resolve();

        override decode(chunk: EncodedVideoChunk): void {
          this.work = this.work.then(async () => {
            await sleep.sleep(TimeSpan.milliseconds(100));
            if (this.state === "configured") super.decode(chunk);
          });
        }

        override async flush(): Promise<void> {
          await this.work;
          await super.flush();
        }
      }
      vi.stubGlobal("VideoDecoder", SlowDecoder);
      onTestFinished(() => void vi.unstubAllGlobals());
    };

    afterEach(() => vi.useRealTimers());

    it("should play each picture at its time, and pause at the end", async () => {
      await record();
      await goTo(2);
      const seen = watch();
      holdClock();
      const start = performance.now();
      player.play();
      await pollPlay(() => player.playing).toBe(false);
      expect(seen).toEqual([2, 3, 4, 5, 6, 7]);
      expect(performance.now() - start).toBeGreaterThan(450);
      expect(player.position).toEqual(at(7));
    });

    it("should play from a picture late in a long group", async () => {
      camera.record(START, encode(...LONG));
      await load();
      await goTo(28);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => player.playing).toBe(false);
      expect(seen).toEqual([28, 29, 30, 31]);
      expect(color()).toBe("blue");
    });

    it("should play on after samples that do not decode", async () => {
      const [keyframe, ...rest] = LONG;
      const broken = { ...keyframe, data: keyframe.data.slice(0, 40).fill(1, 12) };
      camera.record(START, [...film(), ...encode(broken, ...rest), ...film()]);
      await load();
      await goTo(6);
      const seen = watch();
      player.setSpeed(4);
      player.play();
      await expect.poll(() => player.playing).toBe(false);
      expect(seen.at(-1)).toBe(47);
    });

    it("should play on after a pause", async () => {
      await record(4);
      await goTo(0);
      player.play();
      await expect.poll(shown).toBeGreaterThan(3);
      player.pause();
      const paused = shown()!;
      expect(player.position).toEqual(at(paused));
      await sleep.sleep(TimeSpan.milliseconds(200));
      expect(shown()).toBe(paused);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(shown).toBeGreaterThan(paused + 2);
      expect(seen.slice(0, 2)).toEqual([paused, paused + 1]);
    });

    it("should decode only a few pictures ahead", async () => {
      await record(40);
      await goTo(0);
      const decode = vi.spyOn(VideoDecoder.prototype, "decode");
      // The faster the play, the more samples are there to decode.
      player.setSpeed(8);
      player.play();
      await expect.poll(shown).toBeGreaterThan(2);
      // WebKit works on up to 16 samples that it no longer counts as waiting.
      expect(decode.mock.calls.length).toBeLessThan(shown()! + 40);
      decode.mockRestore();
    });

    it("should stay at the time of a seek that a pause interrupts", async () => {
      await record(4);
      await goTo(0);
      player.play();
      await expect.poll(shown).toBeGreaterThan(1);
      player.seek(at(20));
      player.pause();
      await expect.poll(shown).toBe(20);
      expect(player.position).toEqual(at(20));
    });

    it("should play faster and slower", async () => {
      await record(20);
      await goTo(0);
      player.setSpeed(8);
      const start = performance.now();
      player.play();
      await expect.poll(shown).toBeGreaterThan(79);
      const elapsed = performance.now() - start;
      expect(elapsed).toBeGreaterThan(900);
      expect(elapsed).toBeLessThan(2500);
    });

    it("should jump over a break in the recording", async () => {
      await record();
      camera.record(at(20_000), film());
      await load();
      await goTo(6);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => player.playing).toBe(false);
      expect(seen).toEqual([6, 7, ...Array.from({ length: 8 }, (_, i) => 20_000 + i)]);
    });

    it("should wait for a keyframe after a break in the middle of a group", async () => {
      await record();
      // The samples that a full disk leaves out hold the start of the group.
      camera.record(at(20), film().slice(2));
      await load();
      await goTo(6);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => player.playing).toBe(false);
      expect(seen).toEqual([6, 7, 22, 23, 24, 25]);
    });

    it("should play on after a seek that interrupts it, once the drag ends", async () => {
      await record(4);
      await goTo(0);
      player.play();
      await expect.poll(shown).toBeGreaterThan(1);
      player.seek(at(20), true);
      await expect.poll(shown).toBe(20);
      await sleep.sleep(TimeSpan.milliseconds(250));
      expect(shown()).toBe(20);
      expect(player.playing).toBe(true);
      player.seek(at(20));
      await expect.poll(shown).toBeGreaterThan(21);
    });

    it("should play on from a seek out of live", async () => {
      await record(4);
      player.seek(at(4));
      await expect.poll(shown).toBeGreaterThan(5);
      expect(player.playing).toBe(true);
    });

    it("should return to live when it reaches what the camera records now", async () => {
      const start = NOW.sub(FRAME.mult(8));
      camera.record(start, film());
      await load();
      player.pauseAt(start);
      player.play();
      await expect.poll(() => player.position).toBeNull();
      expect(player.value().data).toBeNull();
    });

    it("should play what the camera records after the start of the play", async () => {
      const start = NOW.sub(FRAME.mult(8));
      camera.record(start, film());
      await load();
      player.pauseAt(start);
      const seen = watch();
      const decode = vi.spyOn(VideoDecoder.prototype, "decode");
      onTestFinished(() => decode.mockRestore());
      holdClock();
      player.play();
      await pollPlay(() => seen.length).toBeGreaterThan(1);
      core.advance(TimeSpan.seconds(1));
      camera.extend(film());
      // The player returns to live if it runs out of pictures before it reads more.
      await expect.poll(() => decode.mock.calls.length).toBeGreaterThan(film().length);
      const first = Number(START.span(start).valueOf()) / 1e8;
      // The decoder can hold the last picture until it gets the next sample.
      await pollPlay(() => seen.at(-1)).toBeGreaterThan(first + 13);
      expect(seen).toEqual(seen.map((_, i) => first + 1 + i));
    });

    it("should wait for a slow decoder before it returns to live", async () => {
      const start = NOW.sub(FRAME.mult(8));
      camera.record(start, film());
      await load();
      slowDecoder();
      player.pauseAt(start);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => player.position).toBeNull();
      expect(seen[0]).toBe(Number(START.span(start).valueOf()) / 1e8 + 1);
    });

    it("should show each picture of a slow decoder before it returns to live", async () => {
      const start = NOW.sub(FRAME.mult(8));
      camera.record(start, film());
      await load();
      slowDecoder();
      player.pauseAt(start);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => player.position).toBeNull();
      const first = Number(START.span(start).valueOf()) / 1e8;
      expect(seen).toEqual([1, 2, 3, 4, 5, 6, 7].map((i) => first + i));
    });

    it("should play on when the camera records more while a slow decoder works", async () => {
      const start = NOW.sub(FRAME.mult(8));
      const [keyframe, ...rest] = encode(...LONG);
      camera.record(start, [keyframe, ...rest.slice(0, 7)]);
      await load();
      slowDecoder();
      const flush = vi.spyOn(VideoDecoder.prototype, "flush");
      player.pauseAt(start);
      const seen = watch();
      holdClock();
      player.play();
      await pollPlay(() => flush.mock.calls.length).toBe(1);
      core.advance(TimeSpan.seconds(1));
      // None of these is a keyframe.
      camera.extend(rest.slice(7, 12));
      await pollPlay(() => player.position).toBeNull();
      const first = Number(START.span(start).valueOf()) / 1e8;
      expect(seen).toEqual(Array.from({ length: 12 }, (_, i) => first + 1 + i));
    });

    it("should read no more once it is back at live", async () => {
      const start = NOW.sub(FRAME.mult(8));
      camera.record(start, film());
      await load();
      const subscribe = vi.spyOn(client.feed, "subscribe");
      player.pauseAt(start);
      player.play();
      await expect.poll(() => player.position).toBeNull();
      const count = subscribe.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(300));
      expect(subscribe).toHaveBeenCalledTimes(count);
    });

    it("should return to live when a play starts at the end", async () => {
      await record();
      await goTo(7);
      player.play();
      await expect.poll(() => player.position).toBeNull();
    });

    it("should return to live when nothing is recorded", async () => {
      player.value();
      player.pauseAt(at(0));
      player.play();
      expect(player.position).toBeNull();
    });

    it("should stop while the view is hidden", async () => {
      await record(4);
      await goTo(0);
      player.play();
      await expect.poll(shown).toBeGreaterThan(1);
      player.setHeld(true);
      const held = shown()!;
      await sleep.sleep(TimeSpan.milliseconds(250));
      expect(shown()).toBe(held);
      player.setHeld(false);
      await expect.poll(shown).toBeGreaterThan(held + 1);
    });
  });

  describe("recorded", () => {
    describe("polls", () => {
      beforeEach(() => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }));
      afterEach(() => vi.useRealTimers());

      it("should read once each second, however often the view hides", async () => {
        const read = vi.spyOn(client, "timesWithData");
        player.value();
        for (let i = 0; i < 4; i++) {
          player.setHeld(true);
          player.setHeld(false);
        }
        await vi.advanceTimersByTimeAsync(100);
        read.mockClear();
        await vi.advanceTimersByTimeAsync(3000);
        expect(read).toHaveBeenCalledTimes(3);
        player.setHeld(true);
        await vi.advanceTimersByTimeAsync(3000);
        expect(read).toHaveBeenCalledTimes(3);
      });

      it("should read only the newest time range after the first read", async () => {
        const read = vi.spyOn(client, "timesWithData");
        camera.record(START, film());
        camera.record(at(1000), film());
        player.value();
        await vi.advanceTimersByTimeAsync(120_500);
        const starts = read.mock.calls.map(([tr]) => new TimeRange(tr).start);
        expect(starts).toHaveLength(121);
        expect(starts[0]).toEqual(TimeStamp.ZERO);
        expect(new Set(starts.slice(1).map(String))).toEqual(
          new Set([String(at(1000))]),
        );
      });

      it("should show a failed read once, and read again", async () => {
        const read = vi.spyOn(client, "timesWithData");
        read.mockRejectedValue(new Error("no route"));
        player.value();
        await vi.advanceTimersByTimeAsync(2500);
        expect(read).toHaveBeenCalledTimes(3);
        expect(statuses.map((s) => s.message)).toEqual([
          "Failed to find recorded video",
        ]);
      });

      it("should not read again after the Core refuses", async () => {
        const read = vi.spyOn(client, "timesWithData");
        read.mockRejectedValue(new AccessDeniedError("no access"));
        player.value();
        await vi.advanceTimersByTimeAsync(5000);
        expect(read).toHaveBeenCalledOnce();
      });
    });

    it("should drop a time range that a user deletes, also after a failed read", async () => {
      camera.record(START, film());
      camera.record(at(1000), film());
      await load();
      await expect.poll(() => core.streams(core.historyChange.key)).toBe(true);
      const first = camera.timeRanges()[0];
      camera.delete(first);
      vi.spyOn(client, "timesWithData").mockRejectedValueOnce(new Error("no route"));
      core.rewrite(camera.key, first, 0);
      await load();
      expect(player.recorded).toHaveLength(1);
    });

    it("should grow while the camera records", async () => {
      await record();
      camera.extend(film());
      await load();
      expect(player.recorded).toHaveLength(1);
    });

    it("should add a new time range after a break", async () => {
      await record();
      camera.record(at(1000), film());
      await load();
      expect(player.recorded).toHaveLength(2);
    });
  });

  it("should go back to live, and drop its picture and its decoder", async () => {
    await record();
    await goTo(3);
    player.setSpeed(4);
    const close = vi.spyOn(VideoDecoder.prototype, "close");
    player.live();
    expect(close).toHaveBeenCalledOnce();
    close.mockRestore();
    expect(player.position).toBeNull();
    expect(player.speed).toBe(1);
    expect(player.value().data).toBeNull();
  });
});
