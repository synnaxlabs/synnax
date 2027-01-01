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
  DataType,
  disposable,
  scheduler,
  Series,
  sleep,
  TimeSpan,
} from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, type Mock, vi } from "vitest";
import * as z from "zod";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  DisconnectedError,
  InternalError,
  LinkReleaseError,
  MissingCredentialsError,
  NotFoundError,
} from "@/index";
import { query } from "@/query";

class MockHardenedStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  private keysI: channel.Params[];
  readonly updateVi = vi.fn();
  readonly closeVi = vi.fn();
  readonly iteratorVi = vi.fn();
  readonly nextVi = vi.fn();
  readonly reads?: framer.Frame[];
  readonly nextFn?: () => Promise<IteratorResult<framer.Frame>>;

  constructor(
    keys: channel.Key[],
    nextFn?: () => Promise<IteratorResult<framer.Frame>>,
    reads?: framer.Frame[],
  ) {
    this.keysI = [keys];
    this.reads = reads;
    this.nextFn = nextFn;
  }

  get keys(): channel.Key[] {
    return this.keysI.at(-1) as channel.Key[];
  }

  update(keys: channel.Params): Promise<void> {
    this.keysI.push(keys);
    this.updateVi(keys);
    return Promise.resolve();
  }

  close(): void {
    this.closeVi();
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    if (this.reads == null && this.nextFn == null) {
      await sleep.sleep(TimeSpan.milliseconds(1000));
      return { done: true, value: undefined };
    }
    if (this.nextFn != null) return await this.nextFn();
    const fr = this.reads?.shift();
    this.nextVi(fr);
    if (fr == null) return { done: true, value: undefined };

    return { done: false, value: fr };
  }

  async read(): Promise<framer.Frame> {
    const res = await this.next();
    if (res.done) throw new EOF();
    return res.value;
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    this.iteratorVi();
    return this;
  }
}

const createFrameStreamer =
  (frames: framer.Frame[]): framer.StreamOpener =>
  async () => {
    let i = 0;
    return new MockHardenedStreamer([], async () => {
      if (i >= frames.length) return { done: true, value: undefined };
      return { done: false, value: mustAt(frames, i++) };
    });
  };

const createListeners = (
  channel: string,
  schema: z.ZodType,
  onChange: Mock,
): query.Listener[] => [{ channel, records: "documents", schema, onChange }];

interface CacheArgs extends query.CacheParams {
  listeners: query.Listener[];
}

const createCacheArgs = (overrides?: Partial<CacheArgs>): CacheArgs => ({
  onError: vi.fn(),
  onStreamRetry: vi.fn(),
  listeners: [],
  openStreamer: async () => new MockHardenedStreamer([]),
  ...overrides,
});

const createCache = ({ listeners, ...params }: CacheArgs): query.Cache => {
  const cache = new query.Cache(params);
  for (const listener of listeners) cache.listen(listener);
  return cache;
};

const openStreamer = async (args: CacheArgs): Promise<() => Promise<void>> => {
  const cache = createCache(args);
  await cache.ensureStreaming();
  return async () => await cache.close();
};

describe("openStreamer", () => {
  it("should open a streamer on a set of channels", async () => {
    const onChange = vi.fn();
    const schema = z.object({ name: z.string() });
    const frames = [new framer.Frame({ test: new Series([{ name: "test" }]) })];

    const closeStreamer = await openStreamer(
      createCacheArgs({
        listeners: createListeners("test", schema, onChange),
        openStreamer: createFrameStreamer(frames),
      }),
    );

    expect(closeStreamer).toBeDefined();
    await expect.poll(() => onChange.mock.calls.length).toBeGreaterThan(0);
    await closeStreamer();
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(mustAt(onChange.mock.calls, 0)[0]).toEqual([{ name: "test" }]);
  });

  describe("batched frame delivery", () => {
    it("applies each frame after the frame before it", async () => {
      const applied: string[] = [];
      const first = Promise.withResolvers<void>();
      const onChange = vi.fn(async (changed: Array<{ name: string }>) => {
        if (mustAt(changed, 0).name === "a") await first.promise;
        applied.push(mustAt(changed, 0).name);
      });
      const schema = z.object({ name: z.string() });
      const frames = [
        new framer.Frame({ test: new Series([{ name: "a" }]) }),
        new framer.Frame({ test: new Series([{ name: "b" }]) }),
      ];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(onChange).toHaveBeenCalledTimes(1);
      first.resolve();
      await expect.poll(() => applied).toEqual(["a", "b"]);
      await closeStreamer();
    });

    it("resolves applied once each frame received so far has applied", async () => {
      const gate = Promise.withResolvers<void>();
      const onChange = vi.fn(async () => await gate.promise);
      const cache = createCache(
        createCacheArgs({
          listeners: createListeners("test", z.number(), onChange),
          openStreamer: createFrameStreamer([
            new framer.Frame({ test: new Series([1]) }),
          ]),
        }),
      );
      await cache.ensureStreaming();
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      let done = false;
      const applied = cache.applied().then(() => {
        done = true;
      });
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(done).toBe(false);
      gate.resolve();
      await applied;
      await cache.close();
    });

    it("delivers a channel's records from one frame as a single batch", async () => {
      const onChange = vi.fn();
      const schema = z.object({ name: z.string() });
      const frames = [
        new framer.Frame({
          test: new Series([{ name: "a" }, { name: "b" }, { name: "c" }]),
        }),
      ];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBeGreaterThan(0);
      await closeStreamer();
      expect(onChange).toHaveBeenCalledTimes(1);
      expect(mustAt(onChange.mock.calls, 0)[0]).toEqual([
        { name: "a" },
        { name: "b" },
        { name: "c" },
      ]);
    });

    it("delivers the valid samples of a series and passes on the invalid ones", async () => {
      const onChange = vi.fn();
      const onInvalid = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ name: z.string() });
      const frames = [
        new framer.Frame({
          test: new Series([{ name: "a" }, { name: 1 }, { name: 2 }, { name: "c" }]),
        }),
      ];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: [
            { channel: "test", records: "documents", schema, onChange, onInvalid },
          ],
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      await closeStreamer();
      expect(onChange).toHaveBeenCalledExactlyOnceWith([{ name: "a" }, { name: "c" }]);
      expect(onInvalid.mock.calls).toEqual([
        [{ name: 1 }, expect.any(Error)],
        [{ name: 2 }, expect.any(Error)],
      ]);
      expect(onError).toHaveBeenCalledOnce();
      const [err] = mustAt(onError.mock.calls, 0);
      expect(InternalError.matches(err)).toBe(true);
      expect(err.message).toBe("Failed to show a change");
      expect(err.subject).toBe("Documents");
      expect(err.cause.message).toBe("failed to parse streamer change for test");
    });

    it("fetches the key of an invalid record and keeps the frame's valid records", async () => {
      interface Entry {
        key: string;
        value: number;
      }
      const entryZ = z.object({ key: z.string(), value: z.number() });
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((key) => ({ key, value: 9 })),
      );
      const table = new query.Table<string, Entry>({
        name: "documents",
        onError: vi.fn(),
        fetch,
      });
      const listener = query
        .createSetListener<typeof entryZ, string, Entry>("set_ch", entryZ)
        .bind(table);
      const frames = [
        new framer.Frame({
          set_ch: new Series([
            { key: "k1", value: 1 },
            { key: "k2", value: "bad" },
            { key: "k3", value: 3 },
          ]),
        }),
      ];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: [listener],
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => table.get("k2")).toEqual({ key: "k2", value: 9 });
      await closeStreamer();
      expect(fetch).toHaveBeenCalledExactlyOnceWith(["k2"]);
      expect(table.get("k1")).toEqual({ key: "k1", value: 1 });
      expect(table.get("k3")).toEqual({ key: "k3", value: 3 });
    });

    it("coalesces a fetch listener's refetches into one call per frame", async () => {
      interface Entry {
        key: string;
        value: number;
      }
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((key) => ({ key, value: 1 })),
      );
      const table = new query.Table<string, Entry>({
        name: "documents",
        onError: vi.fn(),
        fetch,
      });
      table.set(["k1", "k2", "k3"].map((key) => ({ key, value: 0 })));
      const listener = query
        .createFetchListener<z.ZodString, string, Entry>("fetch_ch", z.string())
        .bind(table);
      const frames = [new framer.Frame({ fetch_ch: new Series(["k1", "k2", "k3"]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: [listener],
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => fetch.mock.calls.length).toBeGreaterThan(0);
      await closeStreamer();
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(fetch).toHaveBeenCalledWith(["k1", "k2", "k3"]);
    });
  });

  describe("Error Handling & Recovery", () => {
    it("should call onError when schema validation fails", async () => {
      const onChange = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ name: z.string(), age: z.number() });
      const frames = [new framer.Frame({ test: new Series([{ name: "test" }]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onError.mock.calls.length).toBeGreaterThan(0);
      expect(onChange).not.toHaveBeenCalled();
      await closeStreamer();
    });

    it("gives onChange the skimmed value, and parses the samples that skim leaves", async () => {
      const onChange = vi.fn();
      const parsed = vi.fn();
      const schema = z
        .object({ fullName: z.string() })
        .superRefine((value) => parsed(value));
      const skim = vi.fn((raw: unknown) =>
        (raw as { full_name: string }).full_name === "short"
          ? { fullName: "skimmed" }
          : undefined,
      );
      const samples = new Series({
        data: [{ full_name: "short" }, { full_name: "whole" }],
        dataType: DataType.JSON,
      });
      const close = await openStreamer(
        createCacheArgs({
          openStreamer: createFrameStreamer([new framer.Frame({ test: samples })]),
          listeners: [
            { channel: "test", records: "documents", schema, skim, onChange },
          ],
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      expect(skim).toHaveBeenCalledWith({ full_name: "short" });
      expect(onChange).toHaveBeenCalledWith([
        { fullName: "skimmed" },
        { fullName: "whole" },
      ]);
      expect(parsed).toHaveBeenCalledExactlyOnceWith({ fullName: "whole" });
      await close();
    });

    it("gives each listener of a channel the same decoded sample", async () => {
      const skims = [vi.fn((raw: unknown) => raw), vi.fn((raw: unknown) => raw)];
      const onChange = vi.fn();
      const close = await openStreamer(
        createCacheArgs({
          openStreamer: createFrameStreamer([
            new framer.Frame({
              test: new Series({ data: [{ key: "k" }], dataType: DataType.JSON }),
            }),
          ]),
          listeners: skims.map((skim) => ({
            channel: "test",
            records: "documents",
            schema: z.unknown(),
            skim,
            onChange,
          })),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(2);
      expect(mustAt(mustAt(skims, 0).mock.calls, 0)[0]).toEqual({ key: "k" });
      expect(mustAt(mustAt(skims, 1).mock.calls, 0)[0]).toBe(
        mustAt(mustAt(skims, 0).mock.calls, 0)[0],
      );
      await close();
    });

    it("gives a large sample to parseSliced, and a small one to the schema", async () => {
      const onChange = vi.fn();
      const text = "x".repeat(300 * 1024);
      const parseSliced = vi.fn(async () => ({ fullName: "sliced" }));
      const close = await openStreamer(
        createCacheArgs({
          openStreamer: createFrameStreamer([
            new framer.Frame({
              test: new Series({
                data: [{ full_name: text }, { full_name: "small" }],
                dataType: DataType.JSON,
              }),
            }),
          ]),
          listeners: [
            {
              channel: "test",
              records: "documents",
              schema: z.object({ fullName: z.string() }),
              parseSliced,
              onChange,
            },
            {
              channel: "test",
              records: "documents",
              schema: z.object({ fullName: z.string() }),
              onChange,
            },
          ],
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(2);
      expect(parseSliced).toHaveBeenCalledExactlyOnceWith(
        { full_name: text },
        expect.any(scheduler.Slicer),
      );
      expect(onChange.mock.calls).toEqual([
        [[{ fullName: "sliced" }, { fullName: "small" }]],
        [[{ fullName: text }, { fullName: "small" }]],
      ]);
      await close();
    });

    it("should continue streaming after a listener throws an error", async () => {
      const listener1 = vi.fn().mockImplementation(() => {
        throw new Error("Listener 1 error");
      });
      const listener2 = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });

      const frames = [
        new framer.Frame({
          test: new Series([{ value: 1 }]),
          test2: new Series([{ value: 2 }]),
        }),
        new framer.Frame({ test2: new Series([{ value: 3 }]) }),
      ];

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema, onChange: listener1 },
        { channel: "test2", records: "documents", schema, onChange: listener2 },
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => listener2.mock.calls.length).toBe(2);
      expect(listener1).toHaveBeenCalledTimes(1);
      expect(onError).toHaveBeenCalledOnce();
      const [err] = mustAt(onError.mock.calls, 0);
      expect(InternalError.matches(err)).toBe(true);
      expect(err.message).toBe("Failed to show a change");
      expect(err.subject).toBe("Documents");
      expect(err.cause).toEqual(
        expect.objectContaining({
          message: "failed to handle streamer change for test",
          cause: expect.objectContaining({ message: "Listener 1 error" }),
        }),
      );
      await closeStreamer();
    });

    it("should handle EOF errors from the underlying streamer gracefully", async () => {
      const onChange = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            let i = 0;
            return new MockHardenedStreamer([], async () => {
              if (i === 0) {
                i++;
                return {
                  done: false,
                  value: new framer.Frame({ test: new Series([{ value: 1 }]) }),
                };
              }
              if (i === 1) {
                i++;
                throw new EOF();
              }
              return { done: true, value: undefined };
            });
          },
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      expect(mustAt(onChange.mock.calls, 0)[0]).toEqual([{ value: 1 }]);
      await sleep.sleep(TimeSpan.milliseconds(100));
      await closeStreamer();
    });

    it("should call subsequent listeners even if the first listener throws an error", async () => {
      const listener1 = vi.fn().mockImplementation(() => {
        throw new Error("Listener 1 error");
      });
      const listener2 = vi.fn();
      const schema = z.object({ value: z.number() });
      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
      ];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: [
            { channel: "test", records: "documents", schema, onChange: listener1 },
            { channel: "test", records: "documents", schema, onChange: listener2 },
          ],
          onError: vi.fn(),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => listener2.mock.calls.length).toBe(2);
      expect(listener1).toHaveBeenCalledTimes(2);
      await closeStreamer();
    });

    it("should recover when an onChange handler rejects", async () => {
      let callCount = 0;
      const onChange = vi.fn().mockImplementation(async () => {
        callCount++;
        if (callCount === 1) throw new Error("Async rejection");
      });
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
        new framer.Frame({ test: new Series([{ value: 3 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBe(3);
      expect(onError.mock.calls.length).toBeGreaterThan(0);
      expect(mustAt(onChange.mock.calls, 1)[0]).toEqual([{ value: 2 }]);
      expect(mustAt(onChange.mock.calls, 2)[0]).toEqual([{ value: 3 }]);
      await closeStreamer();
    });

    it("should not report NotFoundError failures from listeners", async () => {
      const onChange = vi.fn().mockImplementation(() => {
        throw new NotFoundError("gone");
      });
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });
      const frames = [new framer.Frame({ test: new Series([{ value: 1 }]) })];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(onError).not.toHaveBeenCalled();
      await closeStreamer();
    });

    it("should not report offline failures from listeners", async () => {
      let callCount = 0;
      const onChange = vi.fn().mockImplementation(() => {
        callCount++;
        if (callCount === 1) throw new Unreachable({ message: "cannot reach cluster" });
        if (callCount === 2) throw new DisconnectedError("cluster unreachable");
        throw new MissingCredentialsError();
      });
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });
      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
        new framer.Frame({ test: new Series([{ value: 3 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBe(3);
      await sleep.sleep(TimeSpan.milliseconds(50));
      expect(onError).not.toHaveBeenCalled();
      await closeStreamer();
    });
  });

  describe("Multiple Listeners on Same Channel", () => {
    it("should invoke all listeners for a channel when data arrives", async () => {
      const listener1 = vi.fn();
      const listener2 = vi.fn();
      const listener3 = vi.fn();
      const schema = z.object({ value: z.number() });

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema, onChange: listener1 },
        { channel: "test", records: "documents", schema, onChange: listener2 },
        { channel: "test", records: "documents", schema, onChange: listener3 },
      ];

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => listener1.mock.calls.length).toBe(2);
      await expect.poll(() => listener2.mock.calls.length).toBe(2);
      await expect.poll(() => listener3.mock.calls.length).toBe(2);

      for (const listener of [listener1, listener2, listener3]) {
        expect(mustAt(listener.mock.calls, 0)[0]).toEqual([{ value: 1 }]);
        expect(mustAt(listener.mock.calls, 1)[0]).toEqual([{ value: 2 }]);
      }

      await closeStreamer();
    });

    it("should continue invoking other listeners when one fails", async () => {
      const listener1 = vi.fn();
      const listener2 = vi.fn().mockImplementation(() => {
        throw new Error("Listener 2 fails");
      });
      const listener3 = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema, onChange: listener1 },
        { channel: "test", records: "documents", schema, onChange: listener2 },
        { channel: "test", records: "documents", schema, onChange: listener3 },
      ];

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => listener1.mock.calls.length).toBe(2);
      await expect.poll(() => listener3.mock.calls.length).toBe(2);

      // Listener2 should have been called even though it throws
      expect(listener2).toHaveBeenCalledTimes(2);

      // Error handler should have been invoked for each failure
      expect(onError.mock.calls.length).toBeGreaterThanOrEqual(2);

      expect(mustAt(listener1.mock.calls, 0)[0]).toEqual([{ value: 1 }]);
      expect(mustAt(listener1.mock.calls, 1)[0]).toEqual([{ value: 2 }]);
      expect(mustAt(listener3.mock.calls, 0)[0]).toEqual([{ value: 1 }]);
      expect(mustAt(listener3.mock.calls, 1)[0]).toEqual([{ value: 2 }]);

      await closeStreamer();
    });

    it("should maintain consistent execution order for listeners", async () => {
      const executionOrder: string[] = [];
      const listener1 = vi.fn().mockImplementation(() => {
        executionOrder.push("listener1");
      });
      const listener2 = vi.fn().mockImplementation(() => {
        executionOrder.push("listener2");
      });
      const listener3 = vi.fn().mockImplementation(() => {
        executionOrder.push("listener3");
      });
      const schema = z.object({ value: z.number() });

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema, onChange: listener1 },
        { channel: "test", records: "documents", schema, onChange: listener2 },
        { channel: "test", records: "documents", schema, onChange: listener3 },
      ];

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
        new framer.Frame({ test: new Series([{ value: 3 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(9);

      expect(executionOrder[0]).toBe("listener1");
      expect(executionOrder[1]).toBe("listener2");
      expect(executionOrder[2]).toBe("listener3");
      expect(executionOrder[3]).toBe("listener1");
      expect(executionOrder[4]).toBe("listener2");
      expect(executionOrder[5]).toBe("listener3");
      expect(executionOrder[6]).toBe("listener1");
      expect(executionOrder[7]).toBe("listener2");
      expect(executionOrder[8]).toBe("listener3");

      await closeStreamer();
    });

    it("should handle mixed success and failure across multiple listeners", async () => {
      let callCount = 0;
      const listener1 = vi.fn();
      const listener2 = vi.fn().mockImplementation(() => {
        callCount++;
        if (callCount % 2 === 0) throw new Error("Even calls fail");
      });
      const listener3 = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema, onChange: listener1 },
        { channel: "test", records: "documents", schema, onChange: listener2 },
        { channel: "test", records: "documents", schema, onChange: listener3 },
      ];

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
        new framer.Frame({ test: new Series([{ value: 3 }]) }),
        new framer.Frame({ test: new Series([{ value: 4 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => listener1.mock.calls.length).toBe(4);
      await expect.poll(() => listener3.mock.calls.length).toBe(4);

      // Listener2 should have been called all times despite throwing on even calls
      expect(listener2).toHaveBeenCalledTimes(4);

      // Error handler should have been called for even numbered calls (2nd and 4th)
      expect(onError.mock.calls.length).toBeGreaterThanOrEqual(2);

      for (let i = 0; i < 4; i++) {
        expect(mustAt(listener1.mock.calls, i)[0]).toEqual([{ value: i + 1 }]);
        expect(mustAt(listener3.mock.calls, i)[0]).toEqual([{ value: i + 1 }]);
      }

      await closeStreamer();
    });

    it("should handle multiple listeners with different schemas on same channel", async () => {
      const listener1 = vi.fn();
      const listener2 = vi.fn();
      const onError = vi.fn();

      const schema1 = z.object({ value: z.number() });
      const schema2 = z.object({ value: z.string() });

      const listeners: query.Listener[] = [
        { channel: "test", records: "documents", schema: schema1, onChange: listener1 },
        { channel: "test", records: "documents", schema: schema2, onChange: listener2 },
      ];

      // Data that satisfies schema1 but not schema2
      const frames = [new framer.Frame({ test: new Series([{ value: 123 }]) })];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => listener1.mock.calls.length).toBe(1);

      // Listener1 should succeed with number schema
      expect(mustAt(listener1.mock.calls, 0)[0]).toEqual([{ value: 123 }]);

      // Listener2 should fail validation (expecting string, got number)
      expect(listener2).not.toHaveBeenCalled();

      // Error handler should have been called for schema2 validation failure
      expect(onError.mock.calls.length).toBeGreaterThan(0);

      await closeStreamer();
    });
  });

  describe("Channel Name Sorting (Delete Operations)", () => {
    it("should process channels with 'delete' in the name first", async () => {
      const executionOrder: string[] = [];
      const deleteListener = vi.fn().mockImplementation(() => {
        executionOrder.push("delete");
      });
      const createListener = vi.fn().mockImplementation(() => {
        executionOrder.push("create");
      });
      const updateListener = vi.fn().mockImplementation(() => {
        executionOrder.push("update");
      });
      const schema = z.object({ id: z.number() });

      const listeners: query.Listener[] = [
        {
          channel: "user_create",
          records: "documents",
          schema,
          onChange: createListener,
        },
        {
          channel: "user_delete",
          records: "documents",
          schema,
          onChange: deleteListener,
        },
        {
          channel: "user_update",
          records: "documents",
          schema,
          onChange: updateListener,
        },
      ];

      const frames = [
        new framer.Frame({
          user_create: new Series([{ id: 1 }]),
          user_update: new Series([{ id: 2 }]),
          user_delete: new Series([{ id: 3 }]),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(3);

      expect(executionOrder[0]).toBe("delete");
      expect(executionOrder[1]).toBe("create");
      expect(executionOrder[2]).toBe("update");

      await closeStreamer();
    });

    it("should handle multiple delete channels before non-delete channels", async () => {
      const executionOrder: string[] = [];
      const listeners: Record<string, Mock> = {};
      const channels = [
        "sy_range_set",
        "sy_range_delete",
        "user_delete",
        "user_update",
        "permission_delete",
        "permission_grant",
      ];

      const schema = z.object({ id: z.number() });
      const channelListeners: query.Listener[] = [];

      for (const channel of channels) {
        const listener = vi.fn().mockImplementation(() => {
          executionOrder.push(channel);
        });
        listeners[channel] = listener;
        channelListeners.push({
          channel,
          records: "documents",
          schema,
          onChange: listener,
        });
      }

      const frames = [
        new framer.Frame(
          Object.fromEntries(
            channels.map((channel, index) => [channel, new Series([{ id: index }])]),
          ),
        ),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: channelListeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(6);

      // All delete channels should come first
      const deleteChannels = executionOrder.slice(0, 3);
      const nonDeleteChannels = executionOrder.slice(3);

      expect(deleteChannels).toContain("sy_range_delete");
      expect(deleteChannels).toContain("user_delete");
      expect(deleteChannels).toContain("permission_delete");

      expect(nonDeleteChannels).toContain("sy_range_set");
      expect(nonDeleteChannels).toContain("user_update");
      expect(nonDeleteChannels).toContain("permission_grant");

      await closeStreamer();
    });

    it("should apply a delete and a re-create of one record in order", async () => {
      const operations: Array<{ channel: string; data: unknown }> = [];
      const deleteListener = vi.fn().mockImplementation((changed) => {
        operations.push({ channel: "sy_range_delete", data: changed });
      });
      const setListener = vi.fn().mockImplementation((changed) => {
        operations.push({ channel: "sy_range_set", data: changed });
      });

      const rangeSchema = z.object({ key: z.string(), name: z.string() });

      const listeners: query.Listener[] = [
        {
          channel: "sy_range_set",
          records: "documents",
          schema: rangeSchema,
          onChange: setListener,
        },
        {
          channel: "sy_range_delete",
          records: "documents",
          schema: rangeSchema,
          onChange: deleteListener,
        },
      ];

      const frames = [
        new framer.Frame({
          sy_range_set: new Series([{ key: "a", name: "recreated" }]),
          sy_range_delete: new Series([{ key: "a", name: "original" }]),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => operations.length).toBe(2);

      expect(mustAt(operations, 0).channel).toBe("sy_range_delete");
      expect(mustAt(operations, 0).data).toEqual([{ key: "a", name: "original" }]);

      expect(mustAt(operations, 1).channel).toBe("sy_range_set");
      expect(mustAt(operations, 1).data).toEqual([{ key: "a", name: "recreated" }]);

      await closeStreamer();
    });

    it("should handle frames with only delete channels", async () => {
      const executionOrder: string[] = [];
      const schema = z.object({ id: z.number() });
      const listeners: query.Listener[] = [];

      for (const channel of ["user_delete", "role_delete", "permission_delete"]) {
        const listener = vi.fn().mockImplementation(() => {
          executionOrder.push(channel);
        });
        listeners.push({ channel, records: "documents", schema, onChange: listener });
      }

      const frames = [
        new framer.Frame({
          user_delete: new Series([{ id: 1 }]),
          role_delete: new Series([{ id: 2 }]),
          permission_delete: new Series([{ id: 3 }]),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(3);

      // All are delete operations, so sorting won't change their order.
      expect(executionOrder).toContain("user_delete");
      expect(executionOrder).toContain("role_delete");
      expect(executionOrder).toContain("permission_delete");

      await closeStreamer();
    });

    it("should handle frames with no delete channels", async () => {
      const executionOrder: string[] = [];
      const schema = z.object({ id: z.number() });
      const listeners: query.Listener[] = [];

      for (const channel of ["user_create", "role_update", "permission_grant"]) {
        const listener = vi.fn().mockImplementation(() => {
          executionOrder.push(channel);
        });
        listeners.push({ channel, records: "documents", schema, onChange: listener });
      }

      const frames = [
        new framer.Frame({
          user_create: new Series([{ id: 1 }]),
          role_update: new Series([{ id: 2 }]),
          permission_grant: new Series([{ id: 3 }]),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(3);

      // No delete operations, all should be present
      expect(executionOrder).toContain("user_create");
      expect(executionOrder).toContain("role_update");
      expect(executionOrder).toContain("permission_grant");

      await closeStreamer();
    });

    it("should handle 'delete' appearing in different positions of channel name", async () => {
      const executionOrder: string[] = [];
      const schema = z.object({ id: z.number() });
      const channels = [
        "create_user",
        "delete_user", // 'delete' at beginning
        "user_delete", // 'delete' at end
        "user_soft_delete", // 'delete' at end after underscore
        "undelete_user", // contains 'delete' but not a delete operation
        "update_user",
      ];

      const listeners: query.Listener[] = [];
      for (const channel of channels) {
        const listener = vi.fn().mockImplementation(() => {
          executionOrder.push(channel);
        });
        listeners.push({ channel, records: "documents", schema, onChange: listener });
      }

      const frames = [
        new framer.Frame(
          Object.fromEntries(
            channels.map((channel, index) => [channel, new Series([{ id: index }])]),
          ),
        ),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => executionOrder.length).toBe(6);

      const firstFour = executionOrder.slice(0, 4);
      expect(firstFour).toContain("delete_user");
      expect(firstFour).toContain("user_delete");
      expect(firstFour).toContain("user_soft_delete");
      expect(firstFour).toContain("undelete_user");
      const lastTwo = executionOrder.slice(4);
      expect(lastTwo).toContain("create_user");
      expect(lastTwo).toContain("update_user");

      await closeStreamer();
    });
  });

  describe("Data Type Handling", () => {
    const expectStreamed = async (
      schema: z.ZodType,
      series: Series,
      expected: unknown[],
    ): Promise<void> => {
      const onChange = vi.fn();
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer([new framer.Frame({ test: series })]),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      expect(mustAt(onChange.mock.calls, 0)[0]).toEqual(expected);
      await closeStreamer();
    };

    it("should handle JSON data type parsing with schema validation", async () => {
      const data = [
        { name: "Alice", age: 30, active: true },
        { name: "Bob", age: 25, active: false },
      ];
      await expectStreamed(
        z.object({ name: z.string(), age: z.number(), active: z.boolean() }),
        new Series({ data, dataType: DataType.JSON }),
        data,
      );
    });

    it("should handle non-JSON data types with schema parsing", async () => {
      await expectStreamed(
        z.number(),
        new Series({ data: [42, 84], dataType: DataType.FLOAT64 }),
        [42, 84],
      );
    });

    it("should handle string data types with schema validation", async () => {
      await expectStreamed(
        z.string(),
        new Series({ data: ["hello", "world"], dataType: DataType.STRING }),
        ["hello", "world"],
      );
    });

    it("should handle empty series gracefully", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });
      const frames = [new framer.Frame({ other_channel: new Series([{ value: 42 }]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await sleep.sleep(TimeSpan.milliseconds(100));
      expect(onChange).not.toHaveBeenCalled();
      await closeStreamer();
    });

    it("should handle invalid data in series", async () => {
      const onChange = vi.fn();
      const onError = vi.fn();
      const schema = z.object({ value: z.number() });
      const frames = [new framer.Frame({ test: new Series([{ invalid: "data" }]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onError.mock.calls.length).toBeGreaterThan(0);
      expect(onChange).not.toHaveBeenCalled();
      await closeStreamer();
    });

    it("should handle mixed data types with different schemas", async () => {
      const jsonListener = vi.fn();
      const numericListener = vi.fn();
      const onError = vi.fn();

      const jsonSchema = z.object({ id: z.number(), name: z.string() });
      const numericSchema = z.number();

      const listeners: query.Listener[] = [
        {
          channel: "json_channel",
          records: "documents",
          schema: jsonSchema,
          onChange: jsonListener,
        },
        {
          channel: "numeric_channel",
          records: "documents",
          schema: numericSchema,
          onChange: numericListener,
        },
      ];

      const frames = [
        new framer.Frame({
          json_channel: new Series({
            data: [{ id: 1, name: "test" }],
            dataType: DataType.JSON,
          }),
          numeric_channel: new Series({
            data: [42],
            dataType: DataType.FLOAT64,
          }),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners,
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => numericListener.mock.calls.length).toBe(1);
      await expect.poll(() => jsonListener.mock.calls.length).toBe(1);

      expect(mustAt(jsonListener.mock.calls, 0)[0]).toEqual([{ id: 1, name: "test" }]);
      expect(mustAt(numericListener.mock.calls, 0)[0]).toEqual([42]);

      await closeStreamer();
    });

    it("should handle schema validation errors for non-JSON data types", async () => {
      const onChange = vi.fn();
      const onError = vi.fn();
      const schema = z.number();
      const frames = [
        new framer.Frame({
          test: new Series({
            data: ["not_a_number"],
            dataType: DataType.STRING,
          }),
        }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          onError,
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onError.mock.calls.length).toBeGreaterThan(0);
      expect(onChange).not.toHaveBeenCalled();

      await closeStreamer();
    });
  });

  describe("Streamer Lifecycle", () => {
    it("should properly clean up resources when closing", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });

      let mockStreamer: MockHardenedStreamer;
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            mockStreamer = new MockHardenedStreamer([]);
            return mockStreamer;
          },
        }),
      );

      expect(mockStreamer!).toBeDefined();
      expect(mockStreamer!.closeVi).not.toHaveBeenCalled();

      await closeStreamer();

      expect(mockStreamer!.closeVi).toHaveBeenCalledTimes(1);
    });

    it("should wait for a change in flight before the close resolves", async () => {
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const onChange = vi.fn(async () => await gate);
      const schema = z.object({ value: z.number() });
      const frames = [new framer.Frame({ test: new Series([{ value: 1 }]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      let closed = false;
      const closing = closeStreamer().then(() => (closed = true));
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(closed).toBe(false);
      release();
      await closing;
      expect(closed).toBe(true);
    });

    it.each([
      new AccessDeniedError("no permission to stream"),
      new LinkReleaseError("Turbines runs 0.63.0"),
    ])("should report a refused open as denied: %s", async (error) => {
      const onStreamDenied = vi.fn();
      const openStreamer = vi.fn().mockRejectedValue(error);
      const listeners = createListeners("test", z.object({}), vi.fn());
      const args = createCacheArgs({ onStreamDenied, openStreamer, listeners });
      const cache = createCache(args);
      await expect(cache.ensureStreaming()).rejects.toBe(error);
      expect(onStreamDenied).toHaveBeenCalledExactlyOnceWith(error);
      expect(openStreamer).toHaveBeenCalledTimes(1);
      await cache.close();
    });

    it("should wait for a change in flight when the stream already ended", async () => {
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const onChange = vi.fn(async () => await gate);
      const onStreamDenied = vi.fn();
      const schema = z.object({ value: z.number() });
      let opens = 0;
      const cache = createCache(
        createCacheArgs({
          onStreamDenied,
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            if (opens++ > 0) throw new AccessDeniedError("denied");
            let read = false;
            return new MockHardenedStreamer([], async () => {
              if (read) throw new Unreachable();
              read = true;
              const frame = new framer.Frame({ test: new Series([{ value: 1 }]) });
              return { done: false, value: frame };
            });
          },
        }),
      );
      await cache.ensureStreaming();
      await expect.poll(() => onStreamDenied.mock.calls.length).toBe(1);
      expect(onChange).toHaveBeenCalledTimes(1);
      let closed = false;
      const closing = cache.close().then(() => (closed = true));
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(closed).toBe(false);
      release();
      await closing;
      expect(closed).toBe(true);
    });

    it("should wait for a change in flight when closing the socket throws", async () => {
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const onChange = vi.fn(async () => await gate);
      const schema = z.object({ value: z.number() });
      const frames = [new framer.Frame({ test: new Series([{ value: 1 }]) })];
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            const streamer = new MockHardenedStreamer([], undefined, frames);
            streamer.close = () => {
              throw new Error("socket already dead");
            };
            return streamer;
          },
        }),
      );
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      let closed = false;
      const closing = expect(closeStreamer())
        .rejects.toThrow("socket already dead")
        .then(() => (closed = true));
      await sleep.sleep(TimeSpan.milliseconds(10));
      expect(closed).toBe(false);
      release();
      await closing;
      expect(closed).toBe(true);
    });

    it("should stop listeners from receiving data after close", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBe(2);

      const callsBeforeClose = onChange.mock.calls.length;

      await closeStreamer();

      await sleep.sleep(TimeSpan.milliseconds(100));

      expect(onChange.mock.calls.length).toBe(callsBeforeClose);
    });

    it("should allow reopening a streamer after closing", async () => {
      const onChange1 = vi.fn();
      const onChange2 = vi.fn();
      const schema = z.object({ value: z.number() });

      const frames1 = [new framer.Frame({ test: new Series([{ value: 1 }]) })];
      const closeStreamer1 = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange1),
          openStreamer: createFrameStreamer(frames1),
        }),
      );

      await expect.poll(() => onChange1.mock.calls.length).toBe(1);
      expect(mustAt(onChange1.mock.calls, 0)[0]).toEqual([{ value: 1 }]);

      await closeStreamer1();

      const frames2 = [new framer.Frame({ test: new Series([{ value: 2 }]) })];
      const closeStreamer2 = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange2),
          openStreamer: createFrameStreamer(frames2),
        }),
      );

      await expect.poll(() => onChange2.mock.calls.length).toBe(1);
      expect(mustAt(onChange2.mock.calls, 0)[0]).toEqual([{ value: 2 }]);

      expect(onChange1.mock.calls.length).toBe(1);

      await closeStreamer2();
    });

    it("should handle concurrent close calls gracefully", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });

      let mockStreamer: MockHardenedStreamer;
      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            mockStreamer = new MockHardenedStreamer([]);
            return mockStreamer;
          },
        }),
      );

      const closePromises = [closeStreamer(), closeStreamer(), closeStreamer()];

      await Promise.all(closePromises);

      // Close should have been called on underlying streamer
      // (Implementation may call it multiple times or use a guard)
      expect(mockStreamer!.closeVi.mock.calls.length).toBeGreaterThanOrEqual(1);
    });

    it("should handle errors during close gracefully", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: async () => {
            const mockStreamer = new MockHardenedStreamer([]);
            mockStreamer.closeVi.mockImplementation(() => {
              throw new Error("Close error");
            });
            return mockStreamer;
          },
        }),
      );

      await expect(closeStreamer()).rejects.toThrow("Close error");
    });

    it("should handle close during active streaming", async () => {
      const onChange = vi.fn();
      const schema = z.object({ value: z.number() });

      const frames = [
        new framer.Frame({ test: new Series([{ value: 1 }]) }),
        new framer.Frame({ test: new Series([{ value: 2 }]) }),
        new framer.Frame({ test: new Series([{ value: 3 }]) }),
      ];

      const closeStreamer = await openStreamer(
        createCacheArgs({
          listeners: createListeners("test", schema, onChange),
          openStreamer: createFrameStreamer(frames),
        }),
      );

      await expect.poll(() => onChange.mock.calls.length).toBeGreaterThanOrEqual(1);

      await closeStreamer();

      expect(onChange.mock.calls.length).toBeLessThanOrEqual(3);
      expect(onChange.mock.calls.length).toBeGreaterThanOrEqual(1);
    });
  });

  describe("demand", () => {
    it("retries the open after a failed demand", async () => {
      const onStreamLive = vi.fn();
      let opens = 0;
      const cache = createCache(
        createCacheArgs({
          onStreamLive,
          // no reconnect budget: the open failure must reject this demand so
          // the next demand exercises the retry of the memoized open
          breaker: { maxRetries: 0 },
          openStreamer: async () => {
            opens++;
            if (opens === 1) throw new Error("cluster unreachable");
            return new MockHardenedStreamer([]);
          },
        }),
      );
      await expect(cache.ensureStreaming()).rejects.toThrow("cluster unreachable");
      expect(onStreamLive).not.toHaveBeenCalled();
      await expect(cache.ensureStreaming()).resolves.toBeUndefined();
      expect(opens).toBe(2);
      expect(onStreamLive).toHaveBeenCalledTimes(1);
      await cache.close();
    });

    it("joins an open whose opener re-enters demand synchronously", async () => {
      // Reproduces the production shape: opening the change stream resolves
      // channels through the cached read path, which demands the stream again
      // before the first open has resolved.
      let opens = 0;
      const cache: query.Cache = createCache(
        createCacheArgs({
          openStreamer: async () => {
            opens++;
            void cache.ensureStreaming().catch(() => {});
            return new MockHardenedStreamer([]);
          },
        }),
      );
      await expect(cache.ensureStreaming()).resolves.toBeUndefined();
      expect(opens).toBe(1);
      await cache.close();
    });

    it("interrupts a retrying open on close", async () => {
      const cache = createCache(
        createCacheArgs({
          breaker: { baseInterval: TimeSpan.milliseconds(1) },
          openStreamer: async () => {
            throw new Unreachable({ message: "cluster unreachable" });
          },
        }),
      );
      const demanded = cache.ensureStreaming();
      await sleep.sleep(5);
      await cache.close();
      await expect(demanded).resolves.toBeUndefined();
    });

    it("resolves a close that outraces a failing open", async () => {
      let rejectOpen!: (e: Error) => void;
      const cache = createCache(
        createCacheArgs({
          openStreamer: async () =>
            await new Promise((_, reject) => {
              rejectOpen = reject;
            }),
        }),
      );
      const demanded = cache.ensureStreaming();
      const closing = cache.close();
      rejectOpen(new Error("cluster unreachable"));
      // The close retires the stream, so neither the demand nor the close
      // re-reports the open's failure.
      await expect(closing).resolves.toBeUndefined();
      await expect(demanded).resolves.toBeUndefined();
    });
  });
});
