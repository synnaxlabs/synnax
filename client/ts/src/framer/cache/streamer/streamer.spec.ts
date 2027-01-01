// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { alamos } from "@synnaxlabs/alamos";
import { EOF } from "@synnaxlabs/freighter";
import {
  DataType,
  disposable,
  Series,
  sleep,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { channel } from "@/channel";
import { framer } from "@/framer";
import { join } from "@/framer/cache/join";
import { store as cacheStore } from "@/framer/cache/store";
import { streamer as cacheStreamer } from "@/framer/cache/streamer";
import { addTime } from "@/framer/testutil";
import { LinkReleaseError, NotFoundError, UnexpectedError } from "@/index";

/** Gives its frames, then ends once it closes. */
class FakeStream implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  readonly keys: channel.Key[] = [];
  /** Whether the streamer reads it. */
  reading = false;
  private readonly closed = Promise.withResolvers<void>();
  private readonly frames: framer.Frame[];

  constructor(frames: framer.Frame[] = []) {
    this.frames = [...frames];
  }

  update = vi.fn<framer.Streamer["update"]>(async () => {});

  close = vi.fn(() => this.closed.resolve());

  /** The keys of each update. */
  get updates(): channel.Params[] {
    return this.update.mock.calls.map(([keys]) => keys);
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    this.reading = true;
    const value = this.frames.shift();
    if (value != null) return { done: false, value };
    await this.closed.promise;
    return { done: true, value: undefined };
  }

  async read(): Promise<framer.Frame> {
    const { done, value } = await this.next();
    if (done) throw new EOF();
    return value;
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }
}

interface Setup extends Partial<cacheStreamer.MultiplexedProps> {
  /** The streams that the opens give, in order. Defaults to one with no frames. */
  streams?: FakeStream[];
}

/** Creates a streamer that closes at the end of an await using block. */
const createStreamer = ({
  streams = [new FakeStream()],
  store = new cacheStore.Store(),
  joins = new join.Joins(store),
  openStreamer: open = async () => {
    const stream = streams.shift();
    if (stream == null) throw new Error("no streams left");
    return stream;
  },
  ...props
}: Setup = {}) => {
  const instrumentation = new alamos.Instrumentation({
    key: "test",
    logger: new alamos.Logger({ filters: [alamos.logThresholdFilter("error")] }),
  });
  const logged = vi.spyOn(instrumentation.L, "error").mockImplementation(() => {});
  const hooks: cacheStreamer.Hooks[] = [];
  const openStreamer = vi.fn<cacheStreamer.HardenedOpener>(async (config, h) => {
    hooks.push(h);
    return await open(config, h);
  });
  const streamer = new cacheStreamer.Multiplexed({
    store,
    joins,
    openStreamer,
    onWait: () => {},
    instrumentation,
    ...props,
  });
  return {
    streamer,
    store,
    joins,
    hooks,
    logged,
    openStreamer,
    demand: (
      keys: channel.Key[],
      handler: cacheStreamer.FrameHandler = () => {},
      options?: cacheStreamer.DemandOptions,
    ) => streamer.demand(keys, handler, options),
    [Symbol.asyncDispose]: async () => await streamer.close(),
  };
};

const pass = async (ms: number) => await vi.advanceTimersByTimeAsync(ms);

const LOST = new Error("conn lost");

const frameOf = (value: number): framer.Frame =>
  new framer.Frame({
    1: new Series({ data: new Float32Array([value]), alignment: BigInt(value) }),
  });

describe("Multiplexed", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  describe("delivery", () => {
    it("should pass each frame of the stream to the handler", async () => {
      const frames = [1, 2, 3].map(frameOf);
      await using h = createStreamer({ streams: [new FakeStream(frames)] });
      const handler = vi.fn();
      const sub = h.demand([1], handler);
      expect(sub.status(1).variant).toEqual("loading");
      await pass(200);
      expect(handler.mock.calls.map(([grouped]) => grouped)).toEqual(
        frames.map(({ series }) => new Map([[1, series]])),
      );
      sub.close();
      expect(sub.status(1).variant).toEqual("success");
    });

    it("should deliver the series of a key a frame repeats together", async () => {
      const frame = new framer.Frame(
        [1, 1],
        [...frameOf(0).series, ...frameOf(1).series],
      );
      await using h = createStreamer({ streams: [new FakeStream([frame])] });
      const handler = vi.fn();
      h.demand([1], handler);
      await pass(200);
      expect(handler).toHaveBeenCalledTimes(1);
      expect(handler.mock.calls[0][0].get(1)).toEqual(frame.series);
    });
  });

  describe("refused keys", () => {
    const BAD = 3;

    /** Opens streams that refuse each open and update with a key in refused. */
    const createRefusing = (...keys: channel.Key[]) => {
      const refused = new Set(keys);
      const check = (sent: channel.Params): void => {
        const bad = (sent as channel.Key[]).filter((k) => refused.has(k));
        if (bad.length > 0) throw new NotFoundError(`channel ${bad.join()} not found`);
      };
      const opens: channel.Params[] = [];
      const streams: FakeStream[] = [];
      const openStreamer: cacheStreamer.HardenedOpener = async (config) => {
        const { channels } = config as { channels: channel.Key[] };
        opens.push(channels);
        check(channels);
        const stream = new FakeStream();
        stream.update.mockImplementation(async (sent) => check(sent));
        streams.push(stream);
        return stream;
      };
      return { refused, opens, streams, openStreamer };
    };

    it.each([[[1, 2, BAD]], [[BAD, 1, 2]]])(
      "should stream every other key when the open of %j refuses one",
      async (keys) => {
        const { opens, openStreamer } = createRefusing(BAD);
        await using h = createStreamer({ openStreamer });
        const sub = h.demand(keys);
        await pass(1000);
        expect(sub.status(1).variant).toEqual("success");
        expect(sub.status(2).variant).toEqual("success");
        expect(sub.status(BAD).variant).toEqual("error");
        const { length } = opens;
        await pass(10_000);
        expect(opens).toHaveLength(length);
      },
    );

    it("should give the refusal of the only key to its status and its wait", async () => {
      const { openStreamer } = createRefusing(BAD);
      await using h = createStreamer({ openStreamer });
      const sub = h.demand([BAD]);
      const refused = expect(h.streamer.waitAcked([BAD])).rejects.toThrow(
        `channel ${BAD} not found`,
      );
      await pass(200);
      await refused;
      expect(sub.status(BAD).variant).toEqual("error");
    });

    it("should find the refused key of an update with no wait between attempts", async () => {
      const { streams, openStreamer } = createRefusing(BAD);
      await using h = createStreamer({ openStreamer });
      const first = h.demand([1]);
      await pass(1);
      const second = h.demand([2, 4, 5, BAD]);
      await pass(100);
      expect(first.status(1).variant).toEqual("success");
      [2, 4, 5].forEach((k) => expect(second.status(k).variant).toEqual("success"));
      expect(second.status(BAD).variant).toEqual("error");
      expect(streams).toHaveLength(1);
      expect(streams[0].updates.at(-1)).toEqual([1, 2, 4, 5]);
    });

    it("should retry a refused key once its demand returns", async () => {
      const { streams, openStreamer } = createRefusing(BAD);
      await using h = createStreamer({
        openStreamer,
        removalDelay: TimeSpan.milliseconds(10),
      });
      h.demand([1]);
      await pass(200);
      const bad = h.demand([BAD]);
      await pass(1000);
      expect(streams[0].updates).toEqual([[1, BAD], [1]]);
      bad.close();
      await pass(1000);
      const again = h.demand([BAD]);
      await pass(1000);
      expect(streams[0].updates).toEqual([[1, BAD], [1], [1, BAD], [1]]);
      expect(again.status(BAD).variant).toEqual("error");
    });

    it("should stream a new key after a streamed key is deleted", async () => {
      const { refused, opens, openStreamer } = createRefusing();
      await using h = createStreamer({ openStreamer });
      const first = h.demand([1]);
      await pass(200);
      refused.add(1);
      const second = h.demand([2]);
      await pass(1000);
      expect(second.status(2).variant).toEqual("success");
      expect(first.status(1).variant).toEqual("error");
      expect(opens.at(-1)).toEqual([2]);
      const { length } = opens;
      await pass(10_000);
      expect(opens).toHaveLength(length);
    });

    it("should drop a deleted key when another key leaves the stream", async () => {
      const { refused, opens, openStreamer } = createRefusing();
      await using h = createStreamer({
        openStreamer,
        removalDelay: TimeSpan.milliseconds(10),
      });
      const first = h.demand([1]);
      const second = h.demand([2]);
      await pass(200);
      refused.add(1);
      second.close();
      await pass(1000);
      expect(first.status(1).variant).toEqual("error");
      const { length } = opens;
      await pass(10_000);
      expect(opens).toHaveLength(length);
    });
  });

  it("should stream a key untimed only while every demand that holds it is untimed", async () => {
    const stream = new FakeStream();
    await using h = createStreamer({
      streams: [stream],
      removalDelay: TimeSpan.seconds(1),
    });
    const untimed = () => stream.update.mock.lastCall?.[1]?.untimedKeys;
    h.demand([1, 2], () => {}, { untimed: true });
    await pass(200);
    expect(h.openStreamer).toHaveBeenCalledTimes(1);
    expect(h.openStreamer.mock.calls[0][0]).toMatchObject({ untimedKeys: [1, 2] });
    const timed = h.demand([2]);
    await pass(200);
    expect(untimed()).toEqual([1]);
    timed.close();
    await pass(1200);
    expect(untimed()).toEqual([1, 2]);
  });

  describe("open and update", () => {
    it("should open one stream on the next task, with every key of this one", async () => {
      await using h = createStreamer();
      [1, 2, 3].forEach((key) => h.demand([key]));
      expect(h.openStreamer).not.toHaveBeenCalled();
      await pass(1);
      expect(h.openStreamer).toHaveBeenCalledTimes(1);
      expect(h.openStreamer.mock.calls[0][0]).toMatchObject({ channels: [1, 2, 3] });
    });

    it("should update the stream at most once per 100 ms while demand keeps changing", async () => {
      const stream = new FakeStream();
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(1);
      for (let key = 2; key <= 31; key++) {
        h.demand([key]);
        await pass(10);
      }
      await pass(100);
      expect(stream.updates).toHaveLength(3);
      expect(stream.updates.at(-1)).toEqual(
        Array.from({ length: 31 }, (_, i) => i + 1),
      );
    });

    it("should update the one stream when demand changes during a slow open", async () => {
      const stream = new FakeStream();
      await using h = createStreamer({
        openStreamer: async () => {
          await sleep.sleep(TimeSpan.milliseconds(300));
          return stream;
        },
      });
      h.demand([1]);
      await pass(150);
      h.demand([2]);
      await pass(700);
      expect(h.openStreamer).toHaveBeenCalledTimes(1);
      expect(stream.updates).toEqual([[1, 2]]);
    });

    it("should not update the stream when the demanded keys stay the same", async () => {
      const stream = new FakeStream();
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(200);
      h.demand([1]);
      await pass(200);
      expect(stream.update).not.toHaveBeenCalled();
    });

    it("should retry a failed update until it succeeds", async () => {
      const stream = new FakeStream();
      const error = new Error("update boom");
      stream.update.mockRejectedValueOnce(error);
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(200);
      const sub = h.demand([2]);
      await pass(2000);
      expect(stream.updates).toEqual([
        [1, 2],
        [1, 2],
      ]);
      expect(sub.status(2).variant).toEqual("success");
      expect(h.logged).toHaveBeenCalledWith("failed to update streamer", { error });
    });
  });

  describe("drops", () => {
    it("should report reconnecting on a drop and streaming on a reopen", async () => {
      await using h = createStreamer();
      const variants: string[] = [];
      const sub = h.demand([1]);
      sub.onStatusChange((_, s) => variants.push(s.variant));
      await pass(200);
      h.hooks[0].onDrop(LOST);
      expect(sub.status(1).variant).toEqual("warning");
      h.hooks[0].onReopen();
      expect(sub.status(1).variant).toEqual("success");
      expect(variants).toEqual(["success", "warning", "success"]);
    });

    it("should run the drop handlers of open demands only", async () => {
      await using h = createStreamer();
      const sub = h.demand([1]);
      const onDrop = vi.fn();
      sub.onDrop(onDrop);
      await pass(200);
      h.hooks[0].onDrop(LOST);
      expect(onDrop).toHaveBeenCalledTimes(1);
      sub.close();
      h.hooks[0].onDrop(LOST);
      expect(onDrop).toHaveBeenCalledTimes(1);
    });

    it("should run the drop handlers and open a new stream when the stream ends", async () => {
      const [ending, next] = [new FakeStream([frameOf(1)]), new FakeStream()];
      await using h = createStreamer({ streams: [ending, next] });
      const sub = h.demand([1]);
      const onDrop = vi.fn();
      sub.onDrop(onDrop);
      await pass(200);
      expect(onDrop).not.toHaveBeenCalled();
      ending.close();
      await pass(1000);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(next.reading).toBe(true);
      expect(sub.status(1).variant).toEqual("success");
    });

    it("should stream again after an update of a linked Core refuses its opens", async () => {
      const [ending, next] = [new FakeStream(), new FakeStream()];
      const opens = vi
        .fn<() => Promise<FakeStream>>()
        .mockResolvedValueOnce(ending)
        .mockRejectedValueOnce(new LinkReleaseError("Turbines runs 0.63.0"))
        .mockRejectedValueOnce(new LinkReleaseError("Turbines runs 0.63.0"))
        .mockResolvedValue(next);
      await using h = createStreamer({
        openStreamer: async (config, { onReopen, onDrop, signal }) => {
          const hardened = new framer.HardenedStreamer(opens, config, {
            onReopen,
            onDrop,
            onRetry: () => {},
          });
          signal.addEventListener("abort", () => hardened.close());
          await hardened.start();
          return hardened;
        },
      });
      const sub = h.demand([1]);
      await pass(200);
      expect(sub.status(1).variant).toEqual("success");
      ending.close();
      await pass(500);
      expect(sub.status(1).variant).toEqual("warning");
      await pass(60_000);
      expect(opens).toHaveBeenCalledTimes(4);
      expect(next.reading).toBe(true);
      expect(sub.status(1).variant).toEqual("success");
    });

    it("should open a new stream when the stream ends during a slow update", async () => {
      const [ending, next] = [new FakeStream(), new FakeStream()];
      const update = Promise.withResolvers<void>();
      ending.update.mockReturnValue(update.promise);
      await using h = createStreamer({ streams: [ending, next] });
      h.demand([1]);
      await pass(200);
      h.demand([2]);
      await pass(200);
      // The end clears the sent keys before the update still in flight writes the new
      // demand back over them.
      ending.close();
      await pass(0);
      update.resolve();
      await pass(500);
      expect(next.reading).toBe(true);
    });
  });

  describe("failed handlers", () => {
    const BROKEN = new Error("broken handler");
    const fail = (): never => {
      throw BROKEN;
    };

    it("should keep the stream when a frame handler throws", async () => {
      await using h = createStreamer({
        streams: [new FakeStream([1, 2, 3].map(frameOf))],
      });
      const broken = vi.fn(fail);
      h.demand([1], broken);
      const good = vi.fn();
      h.demand([1], good);
      await pass(300);
      expect(broken).toHaveBeenCalledTimes(3);
      expect(good).toHaveBeenCalledTimes(3);
      expect(h.openStreamer).toHaveBeenCalledTimes(1);
      const error = { error: BROKEN };
      expect(h.logged).toHaveBeenCalledWith("stream handler failed", error, true);
    });

    it("should run the other status and drop handlers when one throws", async () => {
      await using h = createStreamer();
      const broken = h.demand([1]);
      broken.onStatusChange(fail);
      broken.onDrop(fail);
      const good = h.demand([1]);
      const [onStatus, onDrop] = [vi.fn(), vi.fn()];
      good.onStatusChange((_, s) => onStatus(s.variant));
      good.onDrop(onDrop);
      await pass(300);
      expect(onStatus.mock.calls).toEqual([["success"]]);
      const error = { error: BROKEN };
      expect(h.logged).toHaveBeenCalledWith("status handler failed", error, true);
      h.hooks[0].onDrop(LOST);
      expect(onDrop).toHaveBeenCalledTimes(1);
      expect(h.logged).toHaveBeenCalledWith("drop handler failed", error, true);
    });

    it("should log a failed handler and read to the console with no instrumentation", async () => {
      using logged = vi.spyOn(console, "error").mockImplementation(() => {});
      const failing = new FakeStream();
      const error = new Error("read failed");
      failing.next = async () => await Promise.reject(error);
      const next = new FakeStream();
      await using h = createStreamer({
        streams: [failing, next],
        instrumentation: undefined,
      });
      h.demand([1]).onStatusChange(fail);
      await pass(1000);
      expect(logged).toHaveBeenCalledWith("status handler failed", BROKEN);
      expect(logged).toHaveBeenCalledWith("streamer run loop failed", error);
      expect(next.reading).toBe(true);
    });
  });

  describe("waitAcked", () => {
    it("should resolve once the stream acks every key", async () => {
      const stream = new FakeStream();
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      const waited = vi.fn();
      void h.streamer.waitAcked([1, 2]).then(waited);
      await pass(200);
      expect(waited).not.toHaveBeenCalled();
      h.demand([2]);
      await pass(200);
      expect(stream.update).toHaveBeenCalledWith([1, 2], {
        waitForAck: true,
        untimedKeys: [],
        renewedUnits: [],
      });
      expect(waited).toHaveBeenCalled();
    });

    it("should wait for the update that adds the time of an untimed key", async () => {
      const stream = new FakeStream();
      const { promise: acked, resolve: ack } = Promise.withResolvers<void>();
      stream.update.mockReturnValue(acked);
      await using h = createStreamer({ streams: [stream] });
      h.demand([1], undefined, { untimed: true });
      await pass(200);
      expect(h.openStreamer.mock.calls[0][0].untimedKeys).toEqual([1]);
      await h.streamer.waitAcked([1]);
      h.demand([1]);
      await pass(200);
      expect(stream.update).toHaveBeenCalledExactlyOnceWith([1], {
        waitForAck: true,
        untimedKeys: [],
        renewedUnits: [],
      });
      const waited = vi.fn();
      void h.streamer.waitAcked([1]).then(waited);
      await pass(10);
      expect(waited).not.toHaveBeenCalled();
      ack();
      await pass(10);
      expect(waited).toHaveBeenCalled();
    });

    it("should wait for the reopen after a drop", async () => {
      await using h = createStreamer();
      h.demand([1]);
      await pass(200);
      h.hooks[0].onDrop(LOST);
      const waited = vi.fn();
      void h.streamer.waitAcked([1]).then(waited);
      await pass(200);
      expect(waited).not.toHaveBeenCalled();
      h.hooks[0].onReopen();
      await pass(0);
      expect(waited).toHaveBeenCalled();
    });

    it("should remove its abort listener when it settles", async () => {
      await using h = createStreamer();
      h.demand([1]);
      const { signal } = new AbortController();
      const added = vi.spyOn(signal, "addEventListener");
      const removed = vi.spyOn(signal, "removeEventListener");
      const waited = h.streamer.waitAcked([1], signal);
      await pass(200);
      await waited;
      expect(removed).toHaveBeenCalledWith("abort", added.mock.calls[0][1]);
    });

    it("should reject when its signal aborts or the streamer closes", async () => {
      await using h = createStreamer();
      const abort = new AbortController();
      const aborted = h.streamer.waitAcked([1], abort.signal);
      abort.abort(new UnexpectedError("join left"));
      await expect(aborted).rejects.toThrow("join left");
      await expect(h.streamer.waitAcked([1], abort.signal)).rejects.toThrow(
        "join left",
      );
      const closed = h.streamer.waitAcked([1]);
      await h.streamer.close();
      const error = new UnexpectedError("telemetry streamer is closed");
      await expect(closed).rejects.toThrow(error);
      await expect(h.streamer.waitAcked([1])).rejects.toThrow(error);
    });
  });

  describe("renewUnit", () => {
    /** Gives the frames that push receives, and holds each update until ack. */
    class LiveStream extends FakeStream {
      private readonly acks: (() => void)[] = [];
      private readonly waiting: ((frame: framer.Frame) => void)[] = [];

      override update = vi.fn<framer.Streamer["update"]>(
        async () => await new Promise<void>((resolve) => this.acks.push(resolve)),
      );

      ack = async (): Promise<void> => {
        this.acks.shift()?.();
        await pass(0);
      };

      push = async (frame: framer.Frame): Promise<void> => {
        this.waiting.shift()?.(frame);
        await pass(0);
      };

      override async next(): Promise<IteratorResult<framer.Frame>> {
        const { promise, resolve } = Promise.withResolvers<framer.Frame>();
        this.waiting.push(resolve);
        const end = super.next();
        return await Promise.race([
          promise.then((value) => ({ done: false as const, value })),
          end,
        ]);
      }
    }

    const frame = (value: number): framer.Frame =>
      new framer.Frame(
        [1, 2],
        [1, 2].map(() => new Series(new Float32Array([value]))),
      );

    /** The keys of each frame that the handler received since the last call. */
    const received = (handler: Mock<cacheStreamer.FrameHandler>): channel.Key[][] => {
      const keys = handler.mock.calls.map(([grouped]) => [...grouped.keys()]);
      handler.mockClear();
      return keys;
    };

    it("should drop the samples of the channel until the Core renews its unit", async () => {
      const stream = new LiveStream();
      await using h = createStreamer({ streams: [stream] });
      const handler = vi.fn<cacheStreamer.FrameHandler>();
      h.demand([1, 2], handler);
      await pass(200);
      await stream.push(frame(1));
      expect(received(handler)).toEqual([[1, 2]]);
      const flush = vi.spyOn(h.joins, "flush");
      h.streamer.renewUnit(1);
      expect(flush.mock.calls).toEqual([[1]]);
      const waited = vi.fn();
      void h.streamer.waitAcked([1]).then(waited);
      await h.streamer.waitAcked([2]);
      await stream.push(frame(2));
      expect(received(handler)).toEqual([[2]]);
      await pass(200);
      expect(stream.update.mock.calls).toEqual([
        [[1, 2], { waitForAck: true, untimedKeys: [], renewedUnits: [1] }],
      ]);
      await stream.push(frame(3));
      expect(received(handler)).toEqual([[2]]);
      expect(waited).not.toHaveBeenCalled();
      await stream.ack();
      expect(waited).toHaveBeenCalled();
      await stream.push(frame(4));
      expect(received(handler)).toEqual([[1, 2]]);
      await pass(1000);
      expect(stream.update).toHaveBeenCalledTimes(1);
    });

    it("should renew a unit again when it changes during the update", async () => {
      const stream = new LiveStream();
      await using h = createStreamer({ streams: [stream] });
      const handler = vi.fn<cacheStreamer.FrameHandler>();
      h.demand([1, 2], handler);
      await pass(200);
      h.streamer.renewUnit(1);
      await pass(200);
      h.streamer.renewUnit(1);
      await stream.ack();
      await stream.push(frame(1));
      expect(received(handler)).toEqual([[2]]);
      await pass(200);
      expect(stream.update.mock.calls.map(([, opts]) => opts?.renewedUnits)).toEqual([
        [1],
        [1],
      ]);
      await stream.ack();
      await stream.push(frame(2));
      expect(received(handler)).toEqual([[1, 2]]);
    });

    it("should hold the wait for a renewed unit through a reconnect", async () => {
      const stream = new LiveStream();
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(200);
      h.streamer.renewUnit(1);
      h.hooks[0].onDrop(LOST);
      h.hooks[0].onReopen();
      const waited = vi.fn();
      void h.streamer.waitAcked([1]).then(waited);
      await pass(200);
      expect(waited).not.toHaveBeenCalled();
      await stream.ack();
      expect(waited).toHaveBeenCalled();
    });

    it("should do nothing for a channel with no demand", async () => {
      const stream = new LiveStream();
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(200);
      h.streamer.renewUnit(2);
      await pass(200);
      expect(stream.update).not.toHaveBeenCalled();
    });
  });

  describe("open blocks", () => {
    const TIMES = [10, 11, 12].map((s) => TimeStamp.seconds(s).valueOf());
    const LOST_RANGE = TimeStamp.seconds(5).range(TimeStamp.seconds(6));

    const createTimes = (clock: channel.Key): Series =>
      new Series({
        data: new BigInt64Array(TIMES),
        dataType: DataType.TIMESTAMP,
        alignment: 0n,
        timeRange: TimeStamp.seconds(10).range(TimeStamp.seconds(13)),
        clock,
      });

    /**
     * Streams one frame with the times of each channel into an open block of a join
     * that waits for nothing. clocks holds the index of each channel, by key.
     */
    const openBlocks = async (
      clocks: Record<channel.Key, channel.Key> = { 1: 1 },
      setup: Setup = {},
    ) => {
      const store = new cacheStore.Store();
      const joins = new join.Joins(store);
      const keys = Object.keys(clocks).map(Number);
      keys.forEach((key) => {
        joins.join(key, clocks[key]);
        const dataType = clocks[key] === key ? DataType.TIMESTAMP : DataType.FLOAT32;
        store.setChannel(
          new channel.Channel({ key, name: `${key}`, dataType }).payload,
        );
      });
      const frame = new framer.Frame(
        keys,
        keys.map((key) => createTimes(clocks[key])),
      );
      new Set(Object.values(clocks)).forEach((clock) => {
        joins.landed(clock, joins.waiting(clock));
        addTime(frame, createTimes(clock));
      });
      const stream = new FakeStream([frame]);
      const h = createStreamer({
        store,
        joins,
        streams: [stream],
        ...setup,
      });
      const subs = keys.map((key) => h.demand([key]));
      await pass(200);
      return {
        ...h,
        stream,
        subs,
        invalidate: vi.spyOn(joins, "invalidate"),
        restart: vi.spyOn(store, "restartSignals"),
        /** The range from the start of the open block of key on. */
        fromOpen: (key: channel.Key) =>
          new TimeRange(store.open(key)!.range.start, TimeStamp.MAX),
      };
    };

    it("should write a channel streamed on another clock than its join's", async () => {
      const store = new cacheStore.Store();
      const joins = new join.Joins(store);
      joins.join(2, 1);
      joins.landed(1, joins.waiting(1));
      const data = new BigInt64Array([TimeStamp.seconds(10).valueOf()]);
      const on = { clock: 9, alignment: 5n };
      const values = new Series({ data: new Float32Array([1]), ...on });
      const frame = new framer.Frame([2], [values]);
      addTime(frame, new Series({ data, dataType: DataType.TIMESTAMP, ...on }));
      await using h = createStreamer({
        store,
        joins,
        streams: [new FakeStream([frame])],
      });
      const handler = vi.fn();
      const sub = h.demand([2], handler);
      await pass(1000);
      expect(sub.status(2).variant).toEqual("success");
      expect(handler).toHaveBeenCalledTimes(1);
      expect([...handler.mock.calls[0][0].keys()]).toEqual([2]);
      const open = store.open(2)!;
      const live = open.buffer!.leadingBuffer!;
      expect(live).toMatchObject(on);
      expect(store.findRaw(9, open.tile)?.stampsOf(live)?.data).toEqual(data);
    });

    it("should close only the blocks of the keys that leave the stream", async () => {
      await using h = await openBlocks(
        { 1: 1, 2: 2 },
        { removalDelay: TimeSpan.milliseconds(50) },
      );
      expect(h.store.open(1)).not.toBeNull();
      expect(h.store.open(2)).not.toBeNull();
      h.subs[1].close();
      await pass(300);
      expect(h.store.open(1)).not.toBeNull();
      expect(h.store.open(2)).toBeNull();
    });

    it("should keep the samples of a block when its last key leaves the stream", async () => {
      await using h = await openBlocks(
        { 1: 1 },
        { removalDelay: TimeSpan.milliseconds(50) },
      );
      expect(h.store.open(1)).not.toBeNull();
      h.subs[0].close();
      await pass(300);
      expect(h.store.open(1)).toBeNull();
      const block = h.store.raw(1, 0);
      expect(block.buffer).toBeNull();
      expect(block.fetched.flatMap((s) => Array.from(s))).toEqual(TIMES);
    });

    it("should close every block when the stream drops", async () => {
      await using h = await openBlocks();
      expect(h.store.open(1)).not.toBeNull();
      h.hooks[0].onDrop(LOST);
      expect(h.store.open(1)).toBeNull();
    });

    it("should close every block when the stream ends", async () => {
      await using h = await openBlocks();
      expect(h.store.open(1)).not.toBeNull();
      h.stream.close();
      await pass(0);
      // The next open fails. One that succeeds drops every block, open or not.
      expect(h.openStreamer).toHaveBeenCalledTimes(2);
      expect(h.store.open(1)).toBeNull();
      expect(h.store.raw(1, 0).buffer).toBeNull();
    });

    it("should outdate every block once the stream opens again after a drop", async () => {
      await using h = await openBlocks();
      h.hooks[0].onDrop(LOST);
      expect(h.invalidate).not.toHaveBeenCalled();
      h.hooks[0].onReopen();
      expect(h.invalidate.mock.calls).toEqual([[]]);
    });

    it("should outdate every block once a new stream replaces one that ended", async () => {
      await using h = await openBlocks();
      h.openStreamer.mockResolvedValueOnce(new FakeStream());
      h.stream.close();
      await pass(1000);
      expect(h.openStreamer).toHaveBeenCalledTimes(2);
      expect(h.invalidate.mock.calls).toEqual([[]]);
    });

    describe("missed samples", () => {
      it("should outdate from the open block on, once per second", async () => {
        await using h = await openBlocks();
        const range = h.fromOpen(1);
        const [{ onMissed }] = h.hooks;
        onMissed();
        onMissed();
        await pass(10);
        expect(h.invalidate.mock.calls).toEqual([[1, range, true]]);
        expect(h.restart).toHaveBeenCalledTimes(1);
        onMissed();
        await pass(500);
        expect(h.restart).toHaveBeenCalledTimes(1);
        await pass(600);
        expect(h.restart).toHaveBeenCalledTimes(2);
        expect(h.subs[0].status(1).variant).toEqual("success");
      });

      it("should outdate from the block that was open at the marker", async () => {
        await using h = await openBlocks();
        const range = h.fromOpen(1);
        h.hooks[0].onMissed();
        // The stream moves past the block before the throttled outdate runs.
        h.store.flush(1);
        expect(h.store.open(1)).toBeNull();
        await pass(10);
        expect(h.invalidate.mock.calls).toEqual([[1, range, true]]);
        expect(h.restart).toHaveBeenCalledTimes(1);
        expect(h.subs[0].status(1).variant).toEqual("success");
      });

      it("should outdate an index that streamed no sample yet", async () => {
        await using h = createStreamer();
        const index = { key: 1, name: "time", dataType: DataType.TIMESTAMP };
        h.store.setChannel(new channel.Channel(index).payload);
        h.demand([1]);
        await pass(200);
        const invalidate = vi.spyOn(h.joins, "invalidate");
        h.hooks[0].onMissed(new Map([[1, LOST_RANGE]]));
        await pass(10);
        expect(invalidate.mock.calls).toEqual([[1, LOST_RANGE, true]]);
      });

      it("should outdate only the ranges that markers name", async () => {
        await using h = await openBlocks({ 1: 1, 2: 2 });
        const fromOpen = h.fromOpen(2);
        const later = TimeStamp.seconds(8).range(TimeStamp.seconds(9));
        const [{ onMissed }] = h.hooks;
        onMissed(new Map([[1, LOST_RANGE]]));
        await pass(10);
        expect(h.invalidate.mock.calls).toEqual([[1, LOST_RANGE, true]]);
        h.invalidate.mockClear();
        await pass(1100);
        onMissed(new Map([[1, later]]));
        onMissed(
          new Map([
            [1, LOST_RANGE],
            [2, TimeRange.ZERO],
          ]),
        );
        await pass(1100);
        expect(h.invalidate.mock.calls).toEqual([
          [1, new TimeRange(LOST_RANGE.start, later.end), true],
          [2, fromOpen, true],
        ]);
      });

      it("should outdate every channel of the index a marker names", async () => {
        await using h = await openBlocks({ 1: 1, 2: 1 });
        h.hooks[0].onMissed(new Map([[1, LOST_RANGE]]));
        await pass(10);
        expect(h.invalidate.mock.calls).toEqual([
          [1, LOST_RANGE, true],
          [2, LOST_RANGE, true],
        ]);
      });

      it("should outdate from the open block on when a marker lacks one range of its index", async () => {
        await using h = await openBlocks({ 1: 1, 2: 1 });
        const ranges = [h.fromOpen(1), h.fromOpen(2)];
        h.hooks[0].onMissed(
          new Map([
            [1, LOST_RANGE],
            [2, TimeRange.ZERO],
          ]),
        );
        await pass(10);
        expect(h.invalidate.mock.calls).toEqual([
          [1, ranges[0], true],
          [2, ranges[1], true],
        ]);
      });

      it("should wake the joins once every range of a marker applies", async () => {
        const woken: join.Wait[][] = [];
        let joins: join.Joins | null = null;
        await using h = await openBlocks(
          { 1: 1, 2: 1 },
          {
            onWait: (indexes) => {
              if (joins != null && indexes.size > 0) woken.push(joins.waiting(1));
            },
          },
        );
        joins = h.joins;
        h.hooks[0].onMissed(new Map([[1, LOST_RANGE]]));
        await pass(10);
        expect(joins.waiting(1)).not.toHaveLength(0);
        expect(woken).toEqual([joins.waiting(1)]);
      });
    });
  });

  describe("close", () => {
    it("should open no stream when it runs before the open", async () => {
      await using h = createStreamer();
      h.demand([1]);
      await h.streamer.close();
      await pass(500);
      expect(h.openStreamer).not.toHaveBeenCalled();
    });

    it("should close the stream of an open that is slow", async () => {
      const stream = new FakeStream();
      await using h = createStreamer({
        openStreamer: async () => {
          await sleep.sleep(TimeSpan.milliseconds(300));
          return stream;
        },
      });
      h.demand([1]);
      await pass(150);
      const closed = h.streamer.close();
      await pass(500);
      await closed;
      expect(h.openStreamer).toHaveBeenCalledTimes(1);
      expect(stream.close).toHaveBeenCalled();
    });

    it.each([1, 2])(
      "should close the stream when its last demand closes %i times",
      async (times) => {
        const stream = new FakeStream();
        await using h = createStreamer({
          streams: [stream],
          removalDelay: TimeSpan.milliseconds(50),
        });
        const sub = h.demand([1]);
        await pass(200);
        expect(stream.close).not.toHaveBeenCalled();
        for (let i = 0; i < times; i++) sub.close();
        await pass(300);
        expect(stream.close).toHaveBeenCalledTimes(1);
      },
    );

    it("should abort only the signal of the stream it has open", async () => {
      await using h = createStreamer({
        streams: [new FakeStream(), new FakeStream()],
        removalDelay: TimeSpan.milliseconds(10),
      });
      const first = h.demand([1]);
      await pass(200);
      first.close();
      await pass(500);
      h.demand([1]);
      await pass(200);
      await h.streamer.close();
      expect(h.hooks.map(({ signal }) => signal.aborted)).toEqual([false, true]);
    });

    it("should refuse a demand after it", async () => {
      await using h = createStreamer();
      await h.streamer.close();
      expect(() => h.demand([1])).toThrow(UnexpectedError);
    });

    it("should not report an update that it ends", async () => {
      const stream = new FakeStream();
      const update = Promise.withResolvers<void>();
      stream.update.mockReturnValue(update.promise);
      await using h = createStreamer({
        // The feed closes its stream when the signal aborts.
        openStreamer: async (_, { signal }) => {
          signal.addEventListener("abort", () => {
            update.reject(new EOF());
            stream.close();
          });
          return stream;
        },
      });
      h.demand([1]);
      await pass(200);
      const sub = h.demand([2]);
      await pass(200);
      expect(stream.update).toHaveBeenCalled();
      await h.streamer.close();
      expect(h.logged).not.toHaveBeenCalled();
      expect(sub.status(2).variant).toEqual("loading");
    });

    it("should not report an open that it ends", async () => {
      await using h = createStreamer({
        openStreamer: async (_, { signal }) =>
          await new Promise<framer.Streamer>((_, reject) =>
            signal.addEventListener("abort", () => reject(new EOF())),
          ),
      });
      const sub = h.demand([1]);
      await pass(200);
      await h.streamer.close();
      expect(h.logged).not.toHaveBeenCalled();
      expect(sub.status(1).variant).toEqual("loading");
    });

    it("should cancel the open and the removal that wait", async () => {
      await using opening = createStreamer();
      const timers = vi.getTimerCount();
      opening.demand([1]);
      expect(vi.getTimerCount()).toBeGreaterThan(timers);
      await opening.streamer.close();
      expect(vi.getTimerCount()).toBe(timers);
      await using removing = createStreamer();
      const sub = removing.demand([1]);
      await pass(200);
      sub.close();
      expect(vi.getTimerCount()).toBeGreaterThan(timers);
      await removing.streamer.close();
      expect(vi.getTimerCount()).toBe(timers);
    });

    it("should log a stream that fails to close, and still be closed", async () => {
      const stream = new FakeStream();
      const error = new Error("close boom");
      stream.close.mockImplementation(() => {
        throw error;
      });
      await using h = createStreamer({ streams: [stream] });
      h.demand([1]);
      await pass(200);
      await h.streamer.close();
      expect(h.logged).toHaveBeenCalledWith("failed to close streamer", { error });
      expect(() => h.demand([2])).toThrow(UnexpectedError);
    });
  });
});
