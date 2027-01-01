// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF, Unreachable } from "@synnaxlabs/freighter";
import {
  type breaker,
  disposable,
  errors,
  Series,
  sleep,
  TimeSpan,
} from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  AuthError,
  BusyError,
  ExpiredTokenError,
  InvalidTokenError,
  LinkDownError,
  LinkReleaseError,
  MissingLicenseError,
  NotFoundError,
  PasswordChangedError,
  SessionEndedError,
  SessionRevokedError,
} from "@/index";
import { FAST_RETRY } from "@/testutil";

const DOWN = new Unreachable({ message: "down" });
const A = new framer.Frame({ 1: new Series([1]) });
const B = new framer.Frame({ 1: new Series([2]) });
const NEVER = new Promise<never>(() => {});

type Read = framer.Frame | Error | Promise<never>;

/** Answers its reads in order, a frame or the error to throw, then ends. */
class FakeStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  keys: channel.Key[] = [1];
  close = vi.fn();
  private readonly reads: Read[];
  private readonly updateError?: Error;

  constructor(reads: Read[] = [], updateError?: Error) {
    this.reads = reads;
    this.updateError = updateError;
  }

  update = vi.fn<framer.Streamer["update"]>(async () => {
    if (this.updateError != null) throw this.updateError;
  });

  read = vi.fn(async (): Promise<framer.Frame> => {
    const next = await (this.reads.shift() ?? new EOF());
    if (next instanceof Error) throw next;
    return next;
  });

  async next(): Promise<IteratorResult<framer.Frame>> {
    try {
      return { done: false, value: await this.read() };
    } catch (err) {
      if (EOF.matches(err)) return { done: true, value: undefined };
      throw errors.fromUnknown(err);
    }
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }
}

/**
 * Ends at its first update, as the Core ends a stream whose update it refuses. The read
 * fails before the update does, or after it when readLast is true.
 */
class RefusingStreamer extends FakeStreamer {
  private readonly ended = Promise.withResolvers<never>();

  constructor(refusal: Error, readLast: boolean) {
    super();
    this.update.mockImplementation(async () => {
      if (readLast) setTimeout(() => this.ended.reject(refusal), 5);
      else {
        this.ended.reject(refusal);
        await sleep.sleep(TimeSpan.milliseconds(1));
      }
      throw refusal;
    });
    this.read.mockImplementation(async () => await this.ended.promise);
  }
}

type Open = framer.Streamer | Error | Promise<framer.Streamer>;

/** @returns an opener that gives its opens in order, and the last one from then on. */
const createOpener = (...opens: Open[]) =>
  vi.fn(async (_: framer.StreamerConfig): Promise<framer.Streamer> => {
    const next = await (opens.length > 1 ? opens.shift()! : opens[0]);
    if (next instanceof Error) throw next;
    return next;
  });

describe("HardenedStreamer", () => {
  /** Opens a hardened streamer that closes when the test finishes. */
  const open = async (
    opener: ReturnType<typeof createOpener>,
    options?: framer.HardenedStreamerOptions,
    config: framer.StreamerConfig = { channels: [1] },
  ) => {
    const hardened = await framer.HardenedStreamer.open(opener, config, {
      breaker: FAST_RETRY,
      onRetry: () => {},
      ...options,
    });
    onTestFinished(() => hardened.close());
    return hardened;
  };

  it("should pass each call to the stream it opens", async () => {
    const streamer = new FakeStreamer([A]);
    const opener = createOpener(streamer);
    const hardened = await open(opener);
    expect(opener).toHaveBeenCalledExactlyOnceWith({ channels: [1] });
    expect(hardened.keys).toEqual([1]);
    await hardened.update([1, 2]);
    expect(streamer.update).toHaveBeenCalledExactlyOnceWith([1, 2], undefined);
    expect(await hardened.read()).toBe(A);
    expect(streamer.read).toHaveBeenCalledTimes(1);
    hardened.close();
    expect(streamer.close).toHaveBeenCalledTimes(1);
  });

  it("should leave the config of its caller as it was after an update", async () => {
    const config = { channels: [1] };
    const hardened = await open(createOpener(new FakeStreamer()), {}, config);
    await hardened.update([1, 2]);
    expect(config).toEqual({ channels: [1] });
  });

  it("should end its iteration and refuse an update after close", async () => {
    const streamer = new FakeStreamer([A, B]);
    const hardened = await open(createOpener(streamer));
    expect((await hardened.next()).value).toBe(A);
    expect((await hardened.next()).value).toBe(B);
    hardened.close();
    expect((await hardened.next()).done).toBe(true);
    await expect(hardened.update([1])).rejects.toThrow(EOF);
    expect(streamer.read).toHaveBeenCalledTimes(2);
  });

  describe("dispose", () => {
    it("should close the stream at the end of a using block", async () => {
      const streamer = new FakeStreamer();
      {
        using _ = await open(createOpener(streamer));
      }
      expect(streamer.close).toHaveBeenCalledTimes(1);
    });

    it("should close the stream once when closed before disposal", async () => {
      const streamer = new FakeStreamer();
      {
        await using hardened = await open(createOpener(streamer));
        hardened.close();
      }
      expect(streamer.close).toHaveBeenCalledTimes(1);
    });
  });

  describe("open", () => {
    it.each<[string, Error, number]>([
      ["retry", DOWN, 3],
      // The auth middleware could not log in again.
      ["retry", new ExpiredTokenError("token expired"), 3],
      ["retry", new SessionEndedError("session ended"), 3],
      ["retry", new InvalidTokenError("invalid token"), 3],
      ["retry", new BusyError("too many logins"), 3],
      ["give up on", new AccessDeniedError("no permission to stream"), 1],
      ["give up on", new NotFoundError("channel 1 not found"), 1],
      ["give up on", new AuthError("invalid credentials"), 1],
      ["give up on", new SessionRevokedError("session revoked"), 1],
      ["give up on", new PasswordChangedError("password changed"), 1],
      ["give up on", new MissingLicenseError("No license is active"), 1],
      ["retry", new LinkDownError("Turbines is off"), 3],
      ["give up on", new LinkReleaseError("Turbines runs 0.63.0"), 1],
    ])("should %s an open that fails with %s", async (_, error, opens) => {
      const opener = createOpener(error);
      const onRetry = vi.fn();
      const breaker = { ...FAST_RETRY, maxRetries: 2 };
      await expect(open(opener, { breaker, onRetry })).rejects.toBe(error);
      expect(opener).toHaveBeenCalledTimes(opens);
      expect(onRetry).toHaveBeenCalledTimes(opens - 1);
    });
  });

  describe("reconnect", () => {
    it("should log a failed open and wait about a second when it has no options", async () => {
      vi.useFakeTimers();
      onTestFinished(() => void vi.useRealTimers());
      const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
      const opener = createOpener(
        new FakeStreamer([DOWN]),
        DOWN,
        new FakeStreamer([A]),
      );
      const hardened = await framer.HardenedStreamer.open(opener, { channels: [1] });
      onTestFinished(() => hardened.close());
      const read = hardened.read();
      await vi.advanceTimersByTimeAsync(700);
      expect(opener).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(600);
      expect(opener).toHaveBeenCalledTimes(2);
      // The second wait is twice the first.
      await vi.advanceTimersByTimeAsync(800);
      expect(opener).toHaveBeenCalledTimes(2);
      await vi.advanceTimersByTimeAsync(1700);
      expect(await read).toBe(A);
      expect(opener).toHaveBeenCalledTimes(3);
      expect(warn).toHaveBeenCalledTimes(1);
    });

    it.each([
      ["the Core ends the stream", new EOF()],
      ["a read fails", DOWN],
    ])("should open again when %s", async (_, error) => {
      const [onDrop, onReopen, onRetry] = [vi.fn(), vi.fn(), vi.fn()];
      const [first, second] = [new FakeStreamer([A, error]), new FakeStreamer([B])];
      const opener = createOpener(first, DOWN, DOWN, DOWN, second);
      const hardened = await open(opener, { onDrop, onReopen, onRetry });
      expect(await hardened.read()).toBe(A);
      expect(onDrop).not.toHaveBeenCalled();
      expect(onReopen).not.toHaveBeenCalled();
      expect(await hardened.read()).toBe(B);
      expect(second.read).toHaveBeenCalledTimes(1);
      expect(opener).toHaveBeenCalledTimes(5);
      expect(onRetry).toHaveBeenCalledTimes(3);
      expect(onDrop).toHaveBeenCalledExactlyOnceWith(error);
      expect(onReopen).toHaveBeenCalledTimes(1);
    });

    it("should open again with the channels of the last update and onMissed", async () => {
      const onMissed = vi.fn();
      const opener = createOpener(new FakeStreamer([DOWN]), new FakeStreamer([A]));
      const hardened = await open(opener, {}, { channels: [1], onMissed });
      expect(opener.mock.lastCall![0]).toMatchObject({ onMissed });
      await hardened.update([1, 2], { untimedKeys: [2] });
      await hardened.read();
      expect(opener).toHaveBeenCalledTimes(2);
      expect(opener.mock.lastCall![0]).toMatchObject({
        channels: [1, 2],
        untimedKeys: [2],
        onMissed,
      });
    });

    it("should back off when reopened streams die at once", async () => {
      const opener = createOpener(new FakeStreamer());
      const breaker = { baseInterval: TimeSpan.milliseconds(30), jitter: 0 };
      const hardened = await open(opener, { breaker });
      const read = expect(hardened.read()).rejects.toThrow(EOF);
      await sleep.sleep(TimeSpan.milliseconds(150));
      // A hot loop would open hundreds of streams in this time.
      expect(opener.mock.calls.length).toBeLessThan(6);
      hardened.close();
      await read;
    });

    it("should end a read at once when closed during the backoff", async () => {
      const opener = createOpener(new FakeStreamer([A, DOWN]), DOWN);
      const breaker = { baseInterval: TimeSpan.seconds(60) };
      const hardened = await open(opener, { breaker });
      await hardened.read();
      const read = expect(hardened.read()).rejects.toThrow(EOF);
      await sleep.sleep(TimeSpan.milliseconds(20));
      const start = performance.now();
      hardened.close();
      hardened.close();
      await read;
      expect(performance.now() - start).toBeLessThan(1000);
      const opens = opener.mock.calls.length;
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(opener).toHaveBeenCalledTimes(opens);
    });

    // A stream older than maxInterval counts as healthy, so its drop opens the next one
    // with no backoff before it.
    const MAX_INTERVAL = TimeSpan.milliseconds(5);
    const age = async () => await sleep.sleep(TimeSpan.milliseconds(20));

    it("should not report a failed open when closed during the backoff after it", async () => {
      const opener = createOpener(new FakeStreamer([A, DOWN]), DOWN);
      const onRetry = vi.fn();
      // maxInterval does not cap the first backoff, so it lasts about 60 seconds.
      const hardened = await open(opener, {
        breaker: { baseInterval: TimeSpan.seconds(60), maxInterval: MAX_INTERVAL },
        onRetry,
      });
      await hardened.read();
      await age();
      const read = expect(hardened.read()).rejects.toThrow(EOF);
      await expect.poll(() => opener.mock.calls.length).toBe(2);
      hardened.close();
      await read;
      expect(onRetry).not.toHaveBeenCalled();
    });

    /** Holds the second open of a hardened streamer while a read waits for it. */
    const holdReopen = async () => {
      const first = new FakeStreamer([A, DOWN]);
      const second = Promise.withResolvers<framer.Streamer>();
      const opener = createOpener(first, second.promise);
      const [onDrop, onReopen] = [vi.fn(), vi.fn()];
      const breaker = { maxInterval: MAX_INTERVAL, jitter: 0 };
      const hardened = await open(opener, { breaker, onDrop, onReopen });
      await hardened.read();
      await age();
      const read = hardened.read().catch((err: unknown) => err);
      await expect.poll(() => opener.mock.calls.length).toBe(2);
      return { hardened, opener, first, second, onDrop, onReopen, read };
    };

    it("should open one stream for an update and a read that wait for it", async () => {
      const { hardened, opener, first, second, onDrop } = await holdReopen();
      const update = hardened.update([1, 2]);
      await age();
      expect(opener).toHaveBeenCalledTimes(2);
      const next = new FakeStreamer([NEVER]);
      second.resolve(next);
      await update;
      expect(next.update).toHaveBeenCalledWith([1, 2], undefined);
      expect(opener).toHaveBeenCalledTimes(2);
      expect(onDrop).toHaveBeenCalledTimes(1);
      hardened.close();
      expect(first.close).toHaveBeenCalled();
      expect(next.close).toHaveBeenCalled();
    });

    it("should close a stream that opens after the close", async () => {
      const { hardened, second, onReopen, read } = await holdReopen();
      hardened.close();
      const next = new FakeStreamer([A]);
      second.resolve(next);
      expect(await read).toBeInstanceOf(EOF);
      expect(next.close).toHaveBeenCalledTimes(1);
      expect(onReopen).not.toHaveBeenCalled();
    });

    it("should reject an update and a read that wait for an open that fails", async () => {
      const { hardened, second, read } = await holdReopen();
      const denied = new AccessDeniedError("no permission to stream");
      const update = expect(hardened.update([1, 2])).rejects.toBe(denied);
      second.reject(denied);
      expect(await read).toBe(denied);
      await update;
    });
  });

  describe("update", () => {
    it.each([
      ["fails", DOWN],
      ["ends", new EOF()],
    ])("should update the reopened stream when the first one %s", async (_, error) => {
      const [first, second] = [new FakeStreamer([], error), new FakeStreamer()];
      first.update.mockResolvedValueOnce();
      const opener = createOpener(first, second);
      const hardened = await open(opener);
      await hardened.update([1]);
      await hardened.update([1, 2], { waitForAck: true });
      expect(second.update).toHaveBeenCalledWith([1, 2], { waitForAck: true });
      expect(opener).toHaveBeenCalledTimes(2);
    });

    it("should throw a definitive refusal and keep the channels it had", async () => {
      const refused = new AccessDeniedError("no access to channel 2");
      const opener = createOpener(
        new FakeStreamer([DOWN], refused),
        new FakeStreamer([A]),
      );
      const onDrop = vi.fn();
      const hardened = await open(opener, { onDrop });
      const update = hardened.update([1, 2], { untimedKeys: [2] });
      await expect(update).rejects.toBe(refused);
      expect(onDrop).not.toHaveBeenCalled();
      expect(await hardened.read()).toBe(A);
      expect(opener).toHaveBeenCalledTimes(2);
      expect(opener.mock.lastCall![0]).toEqual({ channels: [1] });
    });

    describe("when the Core ends the stream with its refusal", () => {
      const REFUSAL = new AccessDeniedError("no access to channel 2");
      // Longer than a spec, so a stream that waits for it never opens.
      const BASE = TimeSpan.seconds(60);

      const refuse = async (breaker: breaker.Config, readLast = false) => {
        const next = new FakeStreamer([A, NEVER]);
        const opener = createOpener(new RefusingStreamer(REFUSAL, readLast), next);
        const onDrop = vi.fn();
        const hardened = await open(opener, { onDrop, breaker });
        const read = hardened.read();
        await sleep.sleep(TimeSpan.milliseconds(20));
        const update = hardened.update([1, 2], { untimedKeys: [2] });
        await expect(update).rejects.toBe(REFUSAL);
        return { hardened, opener, next, onDrop, read };
      };

      it.each([
        ["new", { baseInterval: BASE }],
        ["old", { baseInterval: BASE, maxInterval: TimeSpan.milliseconds(5) }],
      ])("should reopen a %s stream at once with the channels it had", async (_, b) => {
        const { opener, onDrop, read } = await refuse(b);
        expect(await read).toBe(A);
        expect(opener).toHaveBeenCalledTimes(2);
        expect(opener.mock.lastCall![0]).toEqual({ channels: [1] });
        expect(onDrop).toHaveBeenCalledExactlyOnceWith(REFUSAL);
      });

      it.each([
        ["before", false],
        ["after", true],
      ])("should reopen once when the read fails %s the update", async (_, last) => {
        const refused = await refuse({ baseInterval: BASE }, last);
        const { hardened, opener, next, read } = refused;
        await hardened.update([1, 3]);
        expect(next.update).toHaveBeenCalledExactlyOnceWith([1, 3], undefined);
        expect(await read).toBe(A);
        expect(opener).toHaveBeenCalledTimes(2);
      });

      it("should back off when no update caused the refusal", async () => {
        const opener = createOpener(
          new FakeStreamer([REFUSAL]),
          new FakeStreamer([NEVER]),
        );
        const hardened = await open(opener, { breaker: { baseInterval: BASE } });
        await hardened.update([1, 3]);
        const read = expect(hardened.read()).rejects.toThrow(EOF);
        await sleep.sleep(TimeSpan.milliseconds(20));
        expect(opener).toHaveBeenCalledTimes(1);
        hardened.close();
        await read;
      });
    });

    it("should back off when each stream drops at an update", async () => {
      const stream = new FakeStreamer();
      stream.update.mockImplementation(async () => {
        await sleep.sleep(TimeSpan.milliseconds(1));
        throw DOWN;
      });
      const opener = createOpener(stream);
      const breaker = { baseInterval: TimeSpan.milliseconds(30), jitter: 0 };
      const hardened = await open(opener, { breaker });
      const update = expect(hardened.update([1, 2])).rejects.toThrow(EOF);
      await sleep.sleep(TimeSpan.milliseconds(150));
      expect(opener.mock.calls.length).toBeLessThan(6);
      hardened.close();
      await update;
    });

    it("should send an update again when its stream drops right after the ack", async () => {
      const first = new FakeStreamer();
      const ended = Promise.withResolvers<never>();
      first.read.mockImplementation(async () => await ended.promise);
      first.update.mockImplementation(async () => {
        ended.reject(DOWN);
        await sleep.sleep(TimeSpan.ZERO);
      });
      const next = new FakeStreamer([A, NEVER]);
      const hardened = await open(createOpener(first, next));
      const read = hardened.read();
      await hardened.update([1, 2]);
      expect(next.update).toHaveBeenCalledExactlyOnceWith([1, 2], undefined);
      expect(await read).toBe(A);
    });
  });
});

describe("ObservableStreamer", () => {
  it("should give each frame to every observer", async () => {
    await using observable = new framer.ObservableStreamer(new FakeStreamer([A, B]));
    const [first, second] = [vi.fn(), vi.fn()];
    observable.onChange(first);
    observable.onChange(second);
    await expect.poll(() => second.mock.calls).toEqual([[A], [B]]);
    expect(first.mock.calls).toEqual([[A], [B]]);
  });

  it("should give the values of its transform, and skip a frame it refuses", async () => {
    const streamer = new FakeStreamer([A, B, A]);
    await using observable = new framer.ObservableStreamer<string>(streamer, (frame) =>
      frame === A ? ["a", true] : [null, false],
    );
    const onChange = vi.fn();
    observable.onChange(onChange);
    await expect.poll(() => onChange.mock.calls).toEqual([["a"], ["a"]]);
  });

  it("should update the channels of its stream", async () => {
    const streamer = new FakeStreamer();
    await using observable = new framer.ObservableStreamer(streamer);
    await observable.update([3, 4, 5]);
    expect(streamer.update).toHaveBeenCalledWith([3, 4, 5]);
  });

  it("should close its stream at the end of an await using block, and report no failure", async () => {
    const streamer = new FakeStreamer([A]);
    const onDead = vi.fn();
    {
      await using _ = new framer.ObservableStreamer(streamer, undefined, onDead);
    }
    expect(streamer.close).toHaveBeenCalledTimes(1);
    expect(onDead).not.toHaveBeenCalled();
  });

  it.each([
    [
      "the failure of its stream",
      new AccessDeniedError("access revoked"),
      AccessDeniedError,
    ],
    ["an end of its stream that nobody asked for", new EOF(), EOF],
  ])("should report %s", async (_, error, type) => {
    const [onDead, onChange] = [vi.fn(), vi.fn()];
    await using observable = new framer.ObservableStreamer(
      new FakeStreamer([error]),
      undefined,
      onDead,
    );
    observable.onChange(onChange);
    await expect.poll(() => onDead.mock.calls.length).toBe(1);
    expect(onChange).not.toHaveBeenCalled();
    expect(type.matches(onDead.mock.calls[0][0])).toBe(true);
  });
});
