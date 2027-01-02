// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient, type UnaryClient, WebSocketClient } from "@synnaxlabs/freighter";
import {
  binary,
  control,
  DataType,
  record,
  Series,
  TimeSpan,
  url,
} from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { batch } from "@/batch";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import {
  DisconnectedError,
  MultipleFoundError,
  NotFoundError,
  ValidationError,
} from "@/index";
import type { node } from "@/node";
import { project } from "@/project";
import { query } from "@/query";
import { PushStreamer, testCoreAddress } from "@/testutil";

const RENAMED: channel.Payload = {
  key: 1,
  name: "renamed",
  leaseholder: 1,
  dataType: DataType.FLOAT32,
  virtual: true,
  builtin: false,
  calculated: false,
  concurrency: control.Concurrency.exclusive,
  description: "",
  unit: "",
  unitKey: channel.UNLABELED_UNIT,
};
const OTHER: channel.Payload = { ...RENAMED, key: 2, name: "other" };
const SENTINEL: channel.Payload = { ...RENAMED, key: 3, name: "sentinel" };

const G1 = "5c2b3a4e-0f7d-4f5e-9a51-1d2a3b4c5d6e";
const G2 = "7e1f2a3b-4c5d-4e6f-8a9b-0c1d2e3f4a5b";
const CREATED_KEY = channel.keyZ.parse((3 << 20) | 7);
const CREATED: channel.Stored = {
  key: CREATED_KEY,
  name: "created",
  dataType: "float32",
  virtual: false,
  description: "",
  group: undefined,
  unit: 0,
  units: {},
};

/** Returns a frame of another client's create of the channel. */
const createdFrame = (seq: number, created: channel.Stored = CREATED) =>
  new framer.Frame({
    [channel.ACTION_CHANNEL_NAME]: new Series([
      {
        key: created.key,
        dispatchKey: `create-${seq}`,
        seq,
        actions: [{ type: "create", create: { channel: created } }],
      },
    ]),
  });

const batchReqZ = z.object({
  requests: z.object({ payload: channel.dispatchReqZ }).array(),
});

interface StreamedClientParams {
  /** The actions the Core adds to each dispatch. */
  added?: channel.Action[];
  /** Settles before the Core answers a dispatch. */
  answered?: Promise<void>;
  retrieve?: (q: channel.RetrieveRequest) => Promise<channel.Payload[]>;
  /** Channels that a retrieve by key returns beside the cached ones. */
  stored?: channel.Payload[];
  /** The node that the client is connected to, or null before it knows. */
  host?: node.Key | null;
}

const createStreamedClient = async ({
  added = [],
  answered,
  retrieve,
  stored = [],
  host = 1,
}: StreamedClientParams = {}) => {
  const dispatchKeys: string[] = [];
  const usesRetrieves: channel.Key[][] = [];
  const unary: UnaryClient = {
    use: () => {},
    send: async <RQ extends z.ZodType, RS extends z.ZodType = RQ>(
      target: string,
      req: z.input<RQ> | z.infer<RQ>,
      _: RQ,
      resSchema: RS,
    ): Promise<z.infer<RS>> => {
      if (target === "/channel/retrieve") {
        const q = channel.retrieveRequestZ.parse(req);
        const { includeUses, where } = q;
        if (
          retrieve != null &&
          where?.builtin == null &&
          (where?.key?.in == null || where.used != null)
        )
          return resSchema.parse({ channels: await retrieve(q) });
        const keys = where?.key?.in;
        if (includeUses === true && keys != null) {
          usesRetrieves.push(keys);
          const used = [RENAMED, OTHER, SENTINEL].filter((p) => keys.includes(p.key));
          return resSchema.parse({ channels: used.map((p) => ({ ...p, uses: [] })) });
        }
        return resSchema.parse({ channels: [RENAMED, OTHER, SENTINEL, ...stored] });
      }
      if (target === "/channel/dispatch") {
        dispatchKeys.push(channel.dispatchReqZ.parse(req).dispatchKey);
        await answered;
        return resSchema.parse({ actions: added });
      }
      if (target === "/batch") {
        const { requests } = batchReqZ.parse(req);
        dispatchKeys.push(...requests.map(({ payload }) => payload.dispatchKey));
        return resSchema.parse({ responses: requests.map(() => ({ actions: added })) });
      }
      throw new Error(`unexpected request to ${target}`);
    },
  };
  const stream = new PushStreamer();
  let current = stream;
  let missed: (() => void) | undefined;
  const batches = new batch.Client(unary);
  const cache = new query.Cache({
    openStreamer: async (config) => {
      if (typeof config === "object" && "onMissed" in config) missed = config.onMissed;
      return current;
    },
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: () => {},
  });
  onTestFinished(async () => await cache.close());
  const coreURL = new url.URL(testCoreAddress());
  const file = new HTTPClient({ endpoint: coreURL, codec: binary.JSON_CODEC });
  const frames = new framer.Client({
    stream: new WebSocketClient({ endpoint: coreURL, codec: binary.JSON_CODEC }),
    unary,
    file,
    retrieveChannels: async () => [],
    retrieveTopLevel: async () => [],
    lookUpProject: async () => "",
  });
  const moveNothing = (): batch.Request[] => {
    throw new Error("no spec here moves a member into a group");
  };
  const channels = new channel.Client({
    framer: frames,
    unary,
    writer: new channel.Writer(unary),
    cache,
    batch: batches,
    groups: new group.Client({
      unary,
      cache,
      batch: batches,
      setGroup: record.map(group.MEMBER_RULES, () => moveNothing),
    }),
    projects: new project.Client({ unary, file, cache }),
    node: () => host ?? undefined,
  });
  await cache.ensureStreaming();
  // Frames apply in order, so the delete applies after the late echo.
  const pushLateEcho = async (key: channel.Key, echo: channel.Action[]) => {
    stream.push(
      new framer.Frame({
        [channel.ACTION_CHANNEL_NAME]: new Series([
          { key, dispatchKey: dispatchKeys[0], seq: 1, actions: echo },
        ]),
      }),
    );
    stream.push(
      new framer.Frame({
        [channel.DELETE_CHANNEL_NAME]: new Series({
          data: new Uint32Array([SENTINEL.key]),
        }),
      }),
    );
    await expect.poll(() => channels.store.has(SENTINEL.key)).toBe(false);
  };
  await channels.retrieve([RENAMED.key, OTHER.key, SENTINEL.key]);
  return {
    stream,
    channels,
    batches,
    dispatchKeys,
    usesRetrieves,
    pushLateEcho,
    cache,
    miss: () => missed?.(),
    reconnect: () => {
      current = new PushStreamer();
      stream.drop();
    },
  };
};

describe("channel.Client", () => {
  describe("a list that finds two channels at one path", () => {
    const PATH = "pressure.pt_01";
    const IN_3: channel.Payload = { ...RENAMED, key: 11, name: "pt_01", path: PATH };
    const IN_4: channel.Payload = { ...IN_3, key: 12 };
    const PROJECT = "7c1f0a52-4c8e-4a55-9b0e-0d6b1a4f2c11";

    it("should fail with the error of the Core when the list holds the path", async () => {
      const refused = new MultipleFoundError(`multiple channels found at ${PATH}`);
      const { channels } = await createStreamedClient({
        retrieve: async ({ strict }) => {
          if (strict === true) throw refused;
          return [IN_3, IN_4];
        },
      });
      await expect(channels.retrieve([PATH])).rejects.toBe(refused);
    });

    it("should return both when the keys of the list name them", async () => {
      const facility = { ...RENAMED, key: 13, name: "pt_02", path: "facility.pt_02" };
      const { channels } = await createStreamedClient({
        retrieve: async ({ strict }) => {
          expect(strict).not.toBe(true);
          return [IN_3, IN_4, facility];
        },
      });
      const found = await channels.retrieve([IN_3.key, IN_4.key, facility.path]);
      expect(found.map(({ key }) => key)).toEqual([11, 12, 13]);
    });

    it("should return the channel of the project and the channel of a key", async () => {
      const { channels } = await createStreamedClient({
        retrieve: async ({ project }) => {
          expect(project).toBe(PROJECT);
          return [IN_3, IN_4];
        },
      });
      const found = await channels.retrieve([IN_4.key, PATH], { project: PROJECT });
      expect(found.map(({ key }) => key)).toEqual([12, 11]);
    });
  });

  describe("two renames of one channel", () => {
    it("should keep the second name when the echo of the first arrives late", async () => {
      const { channels, pushLateEcho } = await createStreamedClient();
      await channels.rename(RENAMED.key, "first");
      await channels.rename(RENAMED.key, "second");
      await pushLateEcho(RENAMED.key, [channel.rename({ name: "first" })]);
      expect(channels.store.get(RENAMED.key)?.name).toEqual("second");
    });
  });

  describe("two renames of several channels", () => {
    it("should keep the second names when the echo of the first arrives late", async () => {
      const { channels, pushLateEcho } = await createStreamedClient();
      const keys = [RENAMED.key, OTHER.key];
      await channels.rename(keys, ["first", "first other"]);
      await channels.rename(keys, ["second", "second other"]);
      await pushLateEcho(RENAMED.key, [channel.rename({ name: "first" })]);
      expect(channels.store.get(RENAMED.key)?.name).toEqual("second");
    });
  });

  describe("two batch moves of several channels", () => {
    it("should keep the second group when the echo of the first arrives late", async () => {
      const { channels, batches, pushLateEcho } = await createStreamedClient();
      const keys = [RENAMED.key, OTHER.key];
      await batches.send(channels.setGroupRequest(keys, G1));
      await batches.send(channels.setGroupRequest(keys, G2));
      await pushLateEcho(RENAMED.key, group.moveActions(G1));
      expect(channels.store.get(RENAMED.key)?.group).toEqual(G2);
    });
  });

  describe("rename", () => {
    it("should keep the error of a refused rename of one channel", async () => {
      const answered = Promise.withResolvers<void>();
      const { channels } = await createStreamedClient({ answered: answered.promise });
      const renamed = channels.rename(RENAMED.key, "first");
      expect(channels.store.get(RENAMED.key)?.name).toEqual("first");
      const refused = new ValidationError("name is taken");
      answered.reject(refused);
      await expect(renamed).rejects.toBe(refused);
      expect(channels.store.get(RENAMED.key)?.name).toEqual(RENAMED.name);
    });

    it("should send nothing when the optimistic callback fails", async () => {
      const { channels, dispatchKeys } = await createStreamedClient();
      const onOptimistic = () => {
        throw new Error("optimistic failed");
      };
      await expect(
        channels.rename(RENAMED.key, "first", { onOptimistic }),
      ).rejects.toThrow("optimistic failed");
      expect(dispatchKeys).toEqual([]);
      expect(channels.store.get(RENAMED.key)?.name).toEqual(RENAMED.name);
    });
  });

  describe("dispatch", () => {
    it("should cache the fields the Core sets before it resolves", async () => {
      const { channels } = await createStreamedClient({
        added: [channel.set({ path: ["dataType"], value: DataType.INT64.toString() })],
      });
      await channels.dispatch(RENAMED.key, channel.rename({ name: "second" }));
      expect(channels.store.get(RENAMED.key)?.dataType).toEqual(DataType.INT64);
    });
  });

  describe("a reference change", () => {
    it("should refetch the watched uses of only the channels it names", async () => {
      const { stream, channels, usesRetrieves } = await createStreamedClient();
      const q = { where: { key: { in: [RENAMED.key, OTHER.key] } }, includeUses: true };
      const list = channels.watch(q);
      onTestFinished(list.onChange(() => {}));
      await list.retrieve();
      expect(usesRetrieves).toEqual([[RENAMED.key, OTHER.key]]);
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([
            `${channel.TYPE_RESOURCE_ID.type}:${RENAMED.key}`,
            `secret:${OTHER.key}`,
          ]),
        }),
      );
      await expect.poll(() => usesRetrieves.length).toBe(2);
      expect(usesRetrieves[1]).toEqual([RENAMED.key]);
    });
  });

  describe("used", () => {
    const selected = () => ({
      where: { key: { eq: RENAMED.key }, used: { eq: true } },
      includeUses: true,
    });
    const reader = (key: string): channel.Use => ({
      id: { type: "schematic", key },
      direction: "read",
      points: [],
    });
    const change = (stream: PushStreamer, key = RENAMED.key) =>
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([`channel:${key}`]),
        }),
      );

    const pendingReads = async () => {
      const calls: channel.RetrieveRequest[] = [];
      const reads: Array<PromiseWithResolvers<channel.Payload[]>> = [];
      const { channels, stream, cache, miss, reconnect } = await createStreamedClient({
        retrieve: async (q) => {
          calls.push(q);
          const read = Promise.withResolvers<channel.Payload[]>();
          reads.push(read);
          return await read.promise;
        },
      });
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      return { calls, reads, channels, stream, cache, miss, reconnect };
    };

    const pendingList = async (includeUses = true, limit?: number) => {
      const { calls, reads, channels, stream, cache, miss } = await pendingReads();
      const where = limit == null ? selected().where : { used: { eq: true } };
      const watch = channels.watch({ where, includeUses, limit });
      const delivered: number[] = [];
      const subscribe = () =>
        watch.onChange((w) => {
          if (w != null) delivered.push(w.records.length);
        });
      const advance = async (ms = 0) => await vi.advanceTimersByTimeAsync(ms);
      const notify = async (key = RENAMED.key) => {
        change(stream, key);
        await advance();
      };
      return {
        watch,
        subscribe,
        reads,
        delivered,
        notify,
        advance,
        cache,
        channels,
        calls,
        miss,
      };
    };

    const pendingSingle = async (signal?: AbortSignal, event = "link") => {
      const { channels, stream, reads, cache, miss, reconnect } = await pendingReads();
      const watch = channels.watch({ key: RENAMED.key, used: true });
      const delivered: unknown[] = [];
      const stop = watch.onChange((ch, error) => delivered.push(error ?? ch));
      onTestFinished(stop);
      const result = watch.retrieve({ signal }).catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(0);
      if (event === "miss") miss();
      else if (event === "epoch") {
        const epoch = cache.epoch;
        reconnect();
        await vi.advanceTimersByTimeAsync(500);
        expect(cache.epoch).toBeGreaterThan(epoch);
      } else change(stream);
      await vi.advanceTimersByTimeAsync(0);
      return { watch, delivered, reads, result, cache, stop, reconnect };
    };

    it.each(
      ["link", "miss", "epoch"].flatMap((event) => [
        { event, outcome: "first link", before: [], after: [RENAMED] },
        { event, outcome: "last unlink", before: [RENAMED], after: [] },
      ]),
    )(
      "should replace a single answer on $event after the $outcome",
      async ({ event, before, after }) => {
        const { watch, delivered, reads, result } = await pendingSingle(
          undefined,
          event,
        );
        reads[0].resolve(before);
        await vi.advanceTimersByTimeAsync(99);
        expect(delivered).toEqual([]);
        expect(watch.getCached()).toBeUndefined();
        expect(reads).toHaveLength(1);
        const joined = watch.retrieve().catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(1);
        expect(reads).toHaveLength(2);
        reads[1].resolve(after);
        const answer = await result;
        expect(await joined).toBe(answer);
        if (after.length === 0) {
          expect(answer).toBeInstanceOf(NotFoundError);
          expect(watch.getCached()).toBeUndefined();
        } else {
          expect(answer).toMatchObject({ key: RENAMED.key });
          expect(watch.getCached()).toBe(answer);
          expect(delivered).toEqual([answer]);
        }
        await vi.advanceTimersByTimeAsync(500);
        expect(reads).toHaveLength(2);
      },
    );

    it.each(["abort", "close"])(
      "should send no single request after %s",
      async (how) => {
        const { channels, reads, cache } = await pendingReads();
        const watch = channels.watch({ key: RENAMED.key, used: true });
        const controller = new AbortController();
        const reason = new Error("reader left");
        if (how === "close") await cache.close();
        else controller.abort(reason);
        const result = watch
          .retrieve({ signal: controller.signal })
          .catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(200);
        expect(reads).toHaveLength(0);
        if (how === "close") expect(await result).toBeInstanceOf(DisconnectedError);
        else expect(await result).toBe(reason);
      },
    );

    it("should keep a transport error when a link changes", async () => {
      const { reads, result } = await pendingSingle();
      const error = new NotFoundError("missing resource");
      reads[0].reject(error);
      expect(await result).toBe(error);
      await vi.advanceTimersByTimeAsync(500);
      expect(reads).toHaveLength(1);
    });

    it("should recheck a single read that overlaps the new stream after reset", async () => {
      const { watch, reads, result, cache, reconnect } = await pendingSingle();
      reads[0].resolve([]);
      await vi.advanceTimersByTimeAsync(50);
      await cache.reset();
      reconnect();
      const next = watch.retrieve().catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(100);
      expect(cache.epoch).toBeGreaterThan(0);
      expect(reads).toHaveLength(2);
      reads[1].resolve([]);
      await vi.advanceTimersByTimeAsync(100);
      expect(reads).toHaveLength(3);
      reads[2].resolve([RENAMED]);
      expect(await result).toBe(await next);
      expect(watch.getCached()).toMatchObject({ key: RENAMED.key });
    });

    it.each([true, false])(
      "should join a single read after reset with abort=%s",
      async (abort) => {
        const controller = new AbortController();
        const { watch, reads, result, cache, stop, reconnect } = await pendingSingle(
          controller.signal,
        );
        reads[0].resolve([]);
        await vi.advanceTimersByTimeAsync(50);
        await cache.reset();
        stop();
        reconnect();
        await cache.ensureStreaming();
        const delivered: unknown[] = [];
        onTestFinished(watch.onChange((ch) => delivered.push(ch)));
        const next = watch.retrieve();
        await vi.advanceTimersByTimeAsync(100);
        const reason = new Error("original reader left");
        if (abort) controller.abort(reason);
        await vi.advanceTimersByTimeAsync(0);
        const outcome = await Promise.race([result, Promise.resolve("pending")]);
        reads[1].resolve([RENAMED]);
        const answer = await next;
        expect(outcome).toBe(abort ? reason : "pending");
        expect(await result).toBe(abort ? reason : answer);
        expect(watch.getCached()).toBe(answer);
        expect(delivered).toEqual([answer]);
        expect(reads).toHaveLength(2);
      },
    );

    it.each(["delay", "transport"])(
      "should stop a single read in the %s on reset and close",
      async (stage) => {
        const { cache, reads, result } = await pendingSingle();
        if (stage === "delay") reads[0].resolve([]);
        await vi.advanceTimersByTimeAsync(50);
        await cache.reset();
        await cache.close();
        await vi.advanceTimersByTimeAsync(100);
        expect(reads).toHaveLength(1);
        expect(await Promise.race([result, Promise.resolve("pending")])).toBeInstanceOf(
          DisconnectedError,
        );
        if (stage === "transport") reads[0].resolve([RENAMED]);
        await vi.advanceTimersByTimeAsync(200);
        expect(reads).toHaveLength(1);
      },
    );

    it.each(["before", "after"])(
      "should isolate a later abort %s the first selected read joins",
      async (when) => {
        const { channels, reads } = await pendingReads();
        const watch = channels.watch({ ...selected(), one: true });
        const controller = new AbortController();
        const first = watch.retrieve().catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(0);
        const next = watch.retrieve({ signal: controller.signal });
        const reason = new Error("stop the second read");
        const aborted = expect(next).rejects.toBe(reason);
        await vi.advanceTimersByTimeAsync(0);
        if (when === "after") {
          reads[0].resolve([]);
          await vi.advanceTimersByTimeAsync(0);
        }
        controller.abort(reason);
        await aborted;
        if (when === "before") reads[0].resolve([]);
        reads[1].resolve([{ ...RENAMED, uses: [reader(G2)] }]);
        await vi.advanceTimersByTimeAsync(100);
        expect(await first).toMatchObject({ key: RENAMED.key, uses: [reader(G2)] });
        expect(reads).toHaveLength(2);
      },
    );

    it.each([false, true])(
      "should isolate an abort after reset with a prior subscription %s",
      async (maintained) => {
        const { channels, reads, cache, reconnect } = await pendingReads();
        const watch = channels.watch({ ...selected(), one: true });
        if (maintained) onTestFinished(watch.onChange(() => {}));
        const first = watch.retrieve().catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(0);
        await cache.reset();
        reconnect();
        await cache.ensureStreaming();
        // The new epoch also refreshes an existing subscription.
        expect(reads).toHaveLength(maintained ? 2 : 1);
        const delivered: unknown[] = [];
        onTestFinished(watch.onChange((ch) => delivered.push(ch)));
        const controller = new AbortController();
        const next = watch
          .retrieve({ signal: controller.signal })
          .catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(0);
        reads[0].resolve([]);
        await vi.advanceTimersByTimeAsync(0);
        controller.abort();
        expect(await next).toBe(controller.signal.reason);
        if (maintained) reads[1].resolve([]);
        reads[maintained ? 2 : 1].resolve([{ ...RENAMED, uses: [reader(G1)] }]);
        await vi.advanceTimersByTimeAsync(200);
        expect(reads).toHaveLength(maintained ? 3 : 2);
        expect(delivered).toEqual([watch.getCached()]);
        expect(await first).toMatchObject({ key: RENAMED.key, uses: [reader(G1)] });
      },
    );

    it.each(["waiting", "aborted", "failed"])(
      "should respect a %s first reader when two later readers abort on reset",
      async (first) => {
        const { channels, reads, cache } = await pendingReads();
        const watch = channels.watch({ ...selected(), one: true });
        const controller = new AbortController();
        const oldest = watch
          .retrieve(first === "aborted" ? { signal: controller.signal } : undefined)
          .catch((error: unknown) => error);
        const later = [new AbortController(), new AbortController()];
        const results = later.map(({ signal }) =>
          watch.retrieve({ signal }).catch((error: unknown) => error),
        );
        await vi.advanceTimersByTimeAsync(0);
        expect(reads).toHaveLength(3);
        await cache.reset();
        for (const c of later) c.abort();
        expect(await Promise.all(results)).toEqual(later.map((c) => c.signal.reason));
        if (first === "failed") {
          const error = new Error("first read failed");
          reads[0].reject(error);
          expect(await oldest).toBe(error);
        } else if (first === "aborted") {
          controller.abort();
          expect(await oldest).toBe(controller.signal.reason);
        }
        for (const read of reads) read.resolve([]);
        await vi.advanceTimersByTimeAsync(200);
        if (first === "waiting") {
          expect(reads).toHaveLength(4);
          reads[3].resolve([{ ...RENAMED, uses: [reader(G1)] }]);
          expect(await oldest).toMatchObject({ key: RENAMED.key, uses: [reader(G1)] });
        } else expect(reads).toHaveLength(3);
      },
    );

    it.each(["before", "after"])(
      "should preserve a subscriber that joins %s the last reader aborts",
      async (when) => {
        const { channels, reads } = await pendingReads();
        const watch = channels.watch({ ...selected(), one: true });
        const controller = new AbortController();
        const first = watch
          .retrieve({ signal: controller.signal })
          .catch((error: unknown) => error);
        await vi.advanceTimersByTimeAsync(0);
        const delivered: unknown[] = [];
        if (when === "after") controller.abort();
        onTestFinished(watch.onChange((ch) => delivered.push(ch)));
        const joined = watch.retrieve();
        if (when === "before") controller.abort();
        expect(await first).toBe(controller.signal.reason);
        await vi.advanceTimersByTimeAsync(0);
        expect(reads).toHaveLength(when === "after" ? 2 : 1);
        reads[0].resolve([]);
        await vi.advanceTimersByTimeAsync(100);
        expect(delivered).toEqual([]);
        expect(reads).toHaveLength(2);
        reads[1].resolve([{ ...RENAMED, uses: [reader(G2)] }]);
        expect(await joined).toMatchObject({ key: RENAMED.key, uses: [reader(G2)] });
        expect(delivered).toEqual([watch.getCached()]);
      },
    );

    const remove = (stream: PushStreamer, key: channel.Key) =>
      stream.push(
        new framer.Frame({
          [channel.DELETE_CHANNEL_NAME]: new Series({
            data: new Uint32Array([key]),
          }),
        }),
      );

    it.each([false, true])(
      "should report a deleted selected single before refetch with includePath %s",
      async (includePath) => {
        const { channels, reads, stream } = await pendingReads();
        const watch = channels.watch({
          one: true,
          where: { key: { eq: RENAMED.key }, used: { eq: false } },
          includeUses: true,
          includePath,
        });
        const delivered: unknown[] = [];
        onTestFinished(watch.onChange((ch) => delivered.push(ch)));
        const result = watch.retrieve();
        await vi.advanceTimersByTimeAsync(0);
        reads[0].resolve([{ ...RENAMED, uses: [] }]);
        await result;
        remove(stream, RENAMED.key);
        await vi.advanceTimersByTimeAsync(50);
        expect(query.Deleted.matches(watch.getCached())).toBe(true);
        expect(delivered.at(-1)).toBe(watch.getCached());
        await expect(watch.retrieve()).rejects.toBeInstanceOf(NotFoundError);
        expect(reads).toHaveLength(1);
        await vi.advanceTimersByTimeAsync(50);
        reads[1].resolve([]);
        await vi.advanceTimersByTimeAsync(0);
      },
    );

    it.each([false, true])(
      "should keep the surviving projection on deletion for used %s",
      async (used) => {
        const { channels, reads, stream } = await pendingReads();
        const watch = channels.watch({
          where: { key: { in: [RENAMED.key, OTHER.key] }, used: { eq: used } },
          includeUses: true,
        });
        const uses = used ? [reader(G2)] : [];
        const survivor = { ...OTHER, uses };
        const delivered: unknown[] = [];
        onTestFinished(watch.onChange((page) => delivered.push(page)));
        const result = watch.retrieve();
        await vi.advanceTimersByTimeAsync(0);
        reads[0].resolve([{ ...RENAMED, uses: used ? [reader(G1)] : [] }, survivor]);
        await result;
        remove(stream, RENAMED.key);
        await vi.advanceTimersByTimeAsync(50);
        const expected = { records: [{ key: OTHER.key, uses }] };
        expect(delivered.at(-1)).toMatchObject(expected);
        expect(watch.getCached()).toMatchObject(expected);
        expect(reads).toHaveLength(1);
        await vi.advanceTimersByTimeAsync(50);
        reads[1].resolve([survivor]);
        await vi.advanceTimersByTimeAsync(0);
        expect(watch.getCached()).toMatchObject(expected);
      },
    );

    it("should stop a superseded unmaintained single read on close", async () => {
      const { channels, reads, cache } = await pendingReads();
      const watch = channels.watch({ key: RENAMED.key, used: true });
      const first = watch.retrieve().catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(0);
      const next = watch.retrieve();
      await vi.advanceTimersByTimeAsync(0);
      reads[1].resolve([RENAMED]);
      expect(await next).toMatchObject({ key: RENAMED.key });
      await cache.close();
      await vi.advanceTimersByTimeAsync(100);
      expect(await Promise.race([first, Promise.resolve("pending")])).toBeInstanceOf(
        DisconnectedError,
      );
      reads[0].resolve([]);
      await vi.advanceTimersByTimeAsync(200);
      expect(reads).toHaveLength(2);
    });

    it("should give an older single read the newer deletion", async () => {
      const { channels, reads, stream } = await pendingReads();
      const watch = channels.watch({ key: RENAMED.key, used: true });
      const first = watch.retrieve().catch((error: unknown) => error);
      await vi.advanceTimersByTimeAsync(0);
      const next = watch.retrieve();
      await vi.advanceTimersByTimeAsync(0);
      remove(stream, RENAMED.key);
      await vi.advanceTimersByTimeAsync(0);
      reads[1].resolve([RENAMED]);
      await expect(next).rejects.toBeInstanceOf(NotFoundError);
      reads[0].resolve([RENAMED]);
      await vi.advanceTimersByTimeAsync(100);
      expect(reads).toHaveLength(2);
      expect(await first).toBeInstanceOf(NotFoundError);
    });

    it.each(["abort", "close", "abort with a subscriber"])(
      "should stop a single replacement on %s",
      async (how) => {
        const controller = new AbortController();
        const { watch, reads, result, cache, stop } = await pendingSingle(
          controller.signal,
        );
        reads[0].resolve([]);
        await vi.advanceTimersByTimeAsync(50);
        if (how !== "abort with a subscriber") stop();
        if (how === "close") {
          await cache.close();
          expect(await result).toBeInstanceOf(DisconnectedError);
        } else {
          const reason = new Error("reader left");
          controller.abort(reason);
          expect(await result).toBe(reason);
        }
        await vi.advanceTimersByTimeAsync(500);
        if (how === "abort with a subscriber") {
          expect(reads).toHaveLength(2);
          reads[1].resolve([RENAMED]);
          await vi.advanceTimersByTimeAsync(0);
          expect(watch.getCached()).toMatchObject({ key: RENAMED.key });
        } else expect(reads).toHaveLength(1);
      },
    );

    const firstPage = async () => {
      const list = await pendingList(true, 1);
      const stop = list.subscribe();
      onTestFinished(stop);
      const first = list.watch.retrieve();
      await list.advance();
      list.reads[0].resolve([{ ...RENAMED, uses: [reader(G1)] }]);
      const {
        records: [prefix],
      } = await first;
      return { ...list, prefix, stop };
    };

    it("should retain the accepted prefix after growth and a late uses reply", async () => {
      const { channels, watch, advance, calls, reads, prefix } = await firstPage();
      const older = channels.retrieve({
        where: { key: { eq: RENAMED.key } },
        includeUses: true,
      });
      await advance();
      const next = watch.more(1);
      await advance();
      expect(calls[2]).toMatchObject({ limit: 1, after: { key: RENAMED.key } });
      reads[2].resolve([{ ...OTHER, uses: [reader(G2)] }]);
      const page = await next;
      expect(page.records[0]).toBe(prefix);
      expect(page.records.map((ch) => ch.uses)).toEqual([[reader(G1)], [reader(G2)]]);
      reads[1].resolve([{ ...RENAMED, uses: [] }]);
      await older;
      expect(watch.getCached()?.records).toEqual(page.records);
      const end = watch.more(1);
      await advance();
      reads[3].resolve([]);
      expect((await end).end).toBeNull();
      expect((await watch.more(1)).records[0]).toBe(prefix);
      expect(calls).toHaveLength(4);
    });

    it("should honor a larger reader that joins during growth", async () => {
      const { channels, watch, advance, reads, calls } = await firstPage();
      const next = watch.more(1);
      await advance();
      const larger = channels.watch({
        where: { used: { eq: true } },
        includeUses: true,
        limit: 3,
      });
      const sizes: number[] = [];
      onTestFinished(
        larger.onChange((w) => {
          if (w != null) sizes.push(w.records.length);
        }),
      );
      const full = larger.retrieve();
      reads[1].resolve([OTHER]);
      expect((await next).records).toHaveLength(2);
      await advance();
      expect(sizes).toEqual([]);
      expect(calls[2].limit).toBe(3);
      reads[2].resolve([RENAMED, OTHER, SENTINEL]);
      expect((await full).records).toHaveLength(3);
      expect(sizes).toEqual([3]);
    });

    it.each([
      { issue: "prior key", page: [RENAMED, OTHER] },
      { issue: "repeated key", page: [OTHER, OTHER] },
      { issue: "order change", page: [SENTINEL, OTHER] },
    ])("should replace the prefix on a $issue", async ({ page }) => {
      const { watch, advance, calls, reads, delivered } = await firstPage();
      const next = watch.more(2);
      await advance();
      reads[1].resolve(page);
      await advance(200);
      expect(delivered).toEqual([1]);
      expect(calls[2].after).toBeUndefined();
      expect(calls[2].limit).toBe(3);
      reads[2].resolve([RENAMED, OTHER, SENTINEL]);
      expect((await next).records.map((ch) => ch.key)).toEqual([1, 2, 3]);
      expect(delivered).toEqual([1, 3]);
    });

    it.each(["reset", "eviction", "links", "miss"])(
      "should replace an extension after %s without a partial delivery",
      async (event) => {
        const {
          watch,
          advance,
          reads,
          calls,
          notify,
          delivered,
          cache,
          channels,
          miss,
        } = await firstPage();
        const next = watch.more(1);
        await advance();
        if (event === "reset") await cache.reset();
        if (event === "eviction") channels.store.evict(RENAMED.key);
        if (event === "miss") miss();
        if (event === "links") await notify();
        reads[1].resolve([OTHER]);
        await advance(200);
        if (event === "links") {
          await notify();
          await notify();
          reads[2].resolve([RENAMED, OTHER]);
          await advance(200);
        }
        expect(delivered).toEqual([1]);
        expect(calls.at(-1)?.after).toBeUndefined();
        expect(calls.at(-1)?.limit).toBe(2);
        reads.at(-1)?.resolve([{ ...OTHER, uses: [reader(G2)] }]);
        const final = await next;
        expect(final.records.map((ch) => ch.uses)).toEqual([[reader(G2)]]);
        expect(watch.getCached()).toBe(final);
        expect(delivered).toEqual([1, 1]);
        await advance(500);
        expect(calls).toHaveLength(event === "links" ? 4 : 3);
      },
    );

    it.each(["abort", "close"])("should stop growth on %s", async (event) => {
      const { watch, advance, reads, delivered, cache, stop } = await firstPage();
      const controller = new AbortController();
      const next = watch.more(1, { signal: controller.signal });
      await advance();
      stop();
      if (event === "abort") {
        const reason = new Error("the caller left");
        controller.abort(reason);
        await expect(next).rejects.toBe(reason);
      } else {
        await cache.close();
        await expect(next).rejects.toBeInstanceOf(DisconnectedError);
      }
      reads[1].resolve([OTHER]);
      await advance(500);
      expect(delivered).toEqual([1]);
      expect(reads).toHaveLength(2);
    });

    it.each([
      { linked: true, includeUses: true },
      { linked: false, includeUses: false },
    ])(
      "should discard a first page during grace (linked=$linked)",
      async ({ linked, includeUses }) => {
        const { watch, subscribe, reads, delivered, notify, advance } =
          await pendingList(includeUses);
        const stop = subscribe();
        const first = watch.retrieve();
        await advance();
        stop();
        await notify();
        onTestFinished(subscribe());
        reads[0].resolve(linked ? [RENAMED] : []);
        await advance(200);
        expect(delivered).toEqual([]);
        expect(watch.getCached()).toBeUndefined();
        expect(reads).toHaveLength(2);
        const count = linked ? 0 : 1;
        reads[1].resolve(linked ? [] : [RENAMED]);
        expect((await first).records).toHaveLength(count);
        expect(watch.getCached()?.records).toHaveLength(count);
        expect(delivered).toEqual([count]);
        await advance(500);
        expect(reads).toHaveLength(2);
      },
    );

    it("should coalesce changes during consecutive reads and publish once", async () => {
      const { watch, subscribe, reads, delivered, notify, advance } =
        await pendingList();
      onTestFinished(subscribe());
      const first = watch.retrieve();
      await advance();
      for (const n of [1, 2]) {
        await notify();
        await notify();
        await advance(250);
        expect(reads).toHaveLength(n);
        reads[n - 1].resolve([]);
        await advance();
        expect(delivered).toEqual([]);
        expect(watch.getCached()).toBeUndefined();
        expect(reads).toHaveLength(n);
        await advance(200);
        expect(reads).toHaveLength(n + 1);
      }
      await notify(OTHER.key);
      reads[2].resolve([{ ...RENAMED, uses: [reader(G2)] }]);
      expect((await first).records[0]?.uses).toEqual([reader(G2)]);
      expect(delivered).toEqual([1]);
      await advance(500);
      expect(reads).toHaveLength(3);
      await notify();
      await advance(200);
      expect(reads).toHaveLength(4);
      reads[3].resolve([]);
      await advance();
      expect(delivered).toEqual([1, 0]);
    });

    it("should defer an invalid background page until a reader returns", async () => {
      const { watch, subscribe, reads, delivered, notify, advance } =
        await pendingList();
      const stop = subscribe();
      const first = watch.retrieve();
      await advance();
      reads[0].resolve([]);
      await first;
      await notify();
      await advance(200);
      await notify();
      stop();
      reads[1].resolve([RENAMED]);
      await advance(500);
      expect(reads).toHaveLength(2);
      expect(watch.getCached()?.records).toEqual([]);
      onTestFinished(subscribe());
      await advance(200);
      expect(reads).toHaveLength(3);
      reads[2].resolve([]);
      await advance();
      expect(delivered).not.toContain(1);
    });

    it("should abort a queued read without stopping the first one", async () => {
      const { watch, subscribe, reads, advance } = await pendingList();
      onTestFinished(subscribe());
      const first = watch.retrieve();
      await advance();
      const controller = new AbortController();
      const second = watch.retrieve({ signal: controller.signal });
      const reason = new Error("the selection changed");
      controller.abort(reason);
      await expect(second).rejects.toBe(reason);
      reads[0].resolve([]);
      expect((await first).records).toEqual([]);
      await advance(500);
      expect(reads).toHaveLength(1);
    });

    it.each([0, 200])("should keep the other reader on abort at %i ms", async (ms) => {
      const { watch, subscribe, reads, advance, notify, delivered } =
        await pendingList();
      const controller = new AbortController();
      const stop = subscribe();
      onTestFinished(subscribe());
      const first = watch.retrieve({ signal: controller.signal });
      await advance();
      await notify();
      reads[0].resolve([]);
      await advance(ms);
      stop();
      const reason = new Error("abort with a subscriber");
      controller.abort(reason);
      await expect(first).rejects.toBe(reason);
      const abandoned = ms === 0 ? 1 : 2;
      expect(reads).toHaveLength(abandoned);
      await advance(200);
      expect(reads).toHaveLength(abandoned + 1);
      reads[abandoned].resolve([RENAMED]);
      await advance();
      expect(delivered).toEqual([1]);
      if (abandoned === 2) reads[1].resolve([]);
      await advance(500);
      expect(watch.getCached()?.records).toHaveLength(1);
      expect(delivered).toEqual([1]);
      expect(reads).toHaveLength(abandoned + 1);
    });

    it.each(["abort", "close"])("should stop a held retry on %s", async (action) => {
      const { watch, subscribe, reads, delivered, notify, advance, cache } =
        await pendingList();
      const controller = new AbortController();
      const stop = subscribe();
      const first = watch.retrieve({ signal: controller.signal });
      await advance();
      await notify();
      reads[0].resolve([]);
      await advance(200);
      expect(reads).toHaveLength(2);
      const reason = new Error("the caller left");
      stop();
      if (action === "abort") {
        controller.abort(reason);
        await expect(first).rejects.toBe(reason);
      } else {
        await cache.close();
        await expect(first).rejects.toBeInstanceOf(DisconnectedError);
      }
      reads[1].resolve([RENAMED]);
      await advance(500);
      expect(reads).toHaveLength(2);
      expect(delivered).toEqual([]);
      expect(watch.getCached()).toBeUndefined();
    });

    it("should keep an explicit read through reset and report the real error", async () => {
      const { watch, subscribe, reads, delivered, notify, advance, cache } =
        await pendingList();
      onTestFinished(subscribe());
      const first = watch.retrieve();
      await advance();
      await notify();
      reads[0].resolve([RENAMED]);
      await advance(200);
      await cache.reset();
      reads[1].resolve([]);
      await advance(200);
      expect(reads).toHaveLength(3);
      const error = new ValidationError("failed to fetch");
      reads[2].reject(error);
      await expect(first).rejects.toBe(error);
      expect(delivered).toEqual([]);
      expect(watch.getCached()).toBeUndefined();
    });

    it("should admit a hidden use, drop the last one and admit it again", async () => {
      let used = false;
      const { channels, stream } = await createStreamedClient({
        retrieve: async () => (used ? [RENAMED] : []),
      });
      const watch = channels.watch({
        where: { and: [{ or: [{ not: { used: { eq: false } } }] }] },
      });
      onTestFinished(watch.onChange(() => {}));
      expect((await watch.retrieve()).records).toEqual([]);
      for (used of [true, false, true]) {
        change(stream);
        await expect.poll(() => watch.getCached()?.records.length).toBe(used ? 1 : 0);
      }
      expect(watch.getCached()?.records[0]?.uses).toBeUndefined();
    });

    it("should keep a selected reply when an older uses request returns late", async () => {
      const held = Promise.withResolvers<void>();
      const started = Promise.withResolvers<void>();
      const { channels } = await createStreamedClient({
        retrieve: async ({ where }) => {
          if (where?.used != null) return [{ ...RENAMED, uses: [reader(G1)] }];
          started.resolve();
          await held.promise;
          return [{ ...RENAMED, uses: [] }];
        },
      });
      const late = channels.retrieve({
        where: { key: { eq: RENAMED.key } },
        includeUses: true,
      });
      await started.promise;
      const watch = channels.watch(selected());
      onTestFinished(watch.onChange(() => {}));
      const reply = await watch.retrieve();
      held.resolve();
      await late;
      expect(reply.records[0]?.uses).toEqual([reader(G1)]);
      expect(channels.watch(selected()).getCached()?.records[0]?.uses).toEqual([
        reader(G1),
      ]);
    });

    it("should replace visible uses for an unchanged channel and keep reads separate", async () => {
      let uses: channel.Use[] = [reader(G1)];
      let calls = 0;
      const { channels, stream, miss, reconnect } = await createStreamedClient({
        retrieve: async () => {
          calls++;
          return [{ ...RENAMED, uses }];
        },
      });
      const q = selected();
      const watch = channels.watch(q);
      let delivered: channel.Use[] | undefined;
      onTestFinished(
        watch.onChange((window) => {
          delivered = window?.records[0]?.uses;
        }),
      );
      expect((await watch.retrieve()).records[0]?.uses).toEqual(uses);
      uses = [reader(G2)];
      change(stream);
      await expect.poll(() => delivered).toEqual(uses);
      expect(channels.watch(selected()).getCached()?.records[0]?.uses).toEqual(uses);
      uses = [];
      const before = calls;
      expect((await watch.retrieve()).records[0]?.uses).toEqual([reader(G2)]);
      expect(calls).toBe(before);
      expect((await channels.retrieve(q))[0]?.uses).toEqual([]);
      expect(calls).toBe(before + 1);
      expect(watch.getCached()?.records[0]?.uses).toEqual([reader(G2)]);
      miss();
      await expect.poll(() => delivered).toEqual([]);
      uses = [reader(G1)];
      reconnect();
      await expect.poll(() => delivered).toEqual(uses);
    });

    it("should not borrow uses from another query when a reply omits them", async () => {
      const { channels } = await createStreamedClient({
        retrieve: async ({ where }) =>
          where?.used == null ? [{ ...RENAMED, uses: [reader(G1)] }] : [RENAMED],
      });
      const [ordinary] = await channels.retrieve({
        where: { key: { eq: RENAMED.key } },
        includeUses: true,
      });
      expect(ordinary.uses).toEqual([reader(G1)]);
      expect((await channels.retrieve(selected()))[0].uses).toBeUndefined();
    });

    it("should read a reselected key while its earlier request is in flight", async () => {
      const held = Promise.withResolvers<void>();
      const started = Promise.withResolvers<void>();
      let reads = 0;
      const { channels } = await createStreamedClient({
        retrieve: async ({ where }) => {
          if (where?.key?.eq === OTHER.key) return [{ ...OTHER, uses: [] }];
          if (++reads > 1) return [{ ...RENAMED, uses: [reader(G2)] }];
          started.resolve();
          await held.promise;
          return [{ ...RENAMED, uses: [reader(G1)] }];
        },
      });
      const first = channels.retrieve(selected());
      await started.promise;
      const other = selected();
      other.where.key.eq = OTHER.key;
      expect((await channels.retrieve(other))[0].key).toBe(OTHER.key);
      const latest = channels.retrieve(selected());
      held.resolve();
      await first;
      expect((await latest)[0].uses).toEqual([reader(G2)]);
      expect(reads).toBe(2);
    });

    it("should discard a projected reply from before reset", async () => {
      const held = Promise.withResolvers<void>();
      const started = Promise.withResolvers<void>();
      const second = Promise.withResolvers<void>();
      const next = Promise.withResolvers<void>();
      let reads = 0;
      const { channels, cache } = await createStreamedClient({
        retrieve: async () => {
          if (++reads === 1) {
            started.resolve();
            await held.promise;
            return [{ ...RENAMED, uses: [reader(G1)] }];
          }
          next.resolve();
          await second.promise;
          return [{ ...RENAMED, uses: [reader(G2)] }];
        },
      });
      const first = channels.retrieve(selected());
      await started.promise;
      await cache.reset();
      const latest = channels.retrieve(selected());
      await next.promise;
      held.resolve();
      second.resolve();
      expect((await first)[0]?.uses).toEqual([reader(G2)]);
      expect((await latest)[0]?.uses).toEqual([reader(G2)]);
    });

    it("should recheck an empty first response after a missed event", async () => {
      const held = Promise.withResolvers<void>();
      const started = Promise.withResolvers<void>();
      let first = true;
      const { channels, miss } = await createStreamedClient({
        retrieve: async () => {
          if (!first) return [{ ...RENAMED, uses: [] }];
          first = false;
          started.resolve();
          await held.promise;
          return [];
        },
      });
      const watch = channels.watch(selected());
      onTestFinished(watch.onChange(() => {}));
      const result = watch.retrieve();
      await started.promise;
      miss();
      held.resolve();
      await result;
      await expect.poll(() => watch.getCached()?.records[0]?.uses).toEqual([]);
    });
  });

  describe("the calculated flag", () => {
    const RENAMED_STORED: channel.Stored = {
      ...CREATED,
      key: RENAMED.key,
      name: RENAMED.name,
      virtual: true,
    };
    // pushActions pushes acts as another client's dispatch on key, then a rename of
    // OTHER that it waits for, since frames apply in order.
    let seq = 0;
    const pushActions = async (
      { stream, channels }: Awaited<ReturnType<typeof createStreamedClient>>,
      key: channel.Key,
      ...acts: channel.Action[]
    ) => {
      seq++;
      const mark = `mark-${seq}`;
      stream.push(
        new framer.Frame({
          [channel.ACTION_CHANNEL_NAME]: new Series([
            { key, dispatchKey: `other-${seq}`, seq, actions: acts },
            {
              key: OTHER.key,
              dispatchKey: `other-${seq}`,
              seq,
              actions: [channel.rename({ name: mark })],
            },
          ]),
        }),
      );
      await expect.poll(() => channels.store.get(OTHER.key)?.name).toEqual(mark);
    };
    const setOf = (path: string, value: unknown): channel.Action =>
      channel.set({ path: [path], value });

    it("should not mark a virtual channel calculated by its create", async () => {
      const client = await createStreamedClient();
      await pushActions(client, CREATED_KEY, {
        type: "create",
        create: { channel: { ...CREATED, virtual: true } },
      });
      const created = client.channels.store.get(CREATED_KEY);
      expect(created?.calculated).toBe(false);
    });

    it("should mark and unmark a channel only when the Core sets calculated", async () => {
      const client = await createStreamedClient();
      const calculated = () => client.channels.store.get(RENAMED.key)?.calculated;
      await pushActions(client, RENAMED.key, setOf("calculated", true));
      expect(calculated()).toBe(true);
      await pushActions(client, RENAMED.key, setOf("data_type", "float64"));
      expect(calculated()).toBe(true);
      await pushActions(client, RENAMED.key, setOf("calculated", false));
      expect(calculated()).toBe(false);
    });

    it("should keep the calculation fields through other sets and a create", async () => {
      const client = await createStreamedClient();
      const calculation = "9d3e4f5a-6b7c-4d8e-9f0a-1b2c3d4e5f60";
      await pushActions(
        client,
        RENAMED.key,
        setOf("calculated", true),
        setOf("calculation", calculation),
      );
      await pushActions(
        client,
        RENAMED.key,
        setOf("group", G1),
        setOf("data_type", "float64"),
        { type: "create", create: { channel: RENAMED_STORED } },
      );
      const next = client.channels.store.get(RENAMED.key);
      expect(next?.payload.calculation).toEqual(calculation);
      expect(next?.calculated).toBe(true);
    });
  });

  describe("a channel another client creates", () => {
    it.each([
      ["the node of the client", 3, 2],
      ["no node when its key is free", 4095, 4095],
    ])("should lease the channel to %s", async (_, prefix, leaseholder) => {
      const { stream, channels } = await createStreamedClient({ host: 2 });
      const key = channel.keyZ.parse(prefix * 2 ** 20 + 7);
      stream.push(createdFrame(1, { ...CREATED, key }));
      await expect.poll(() => channels.store.get(key)?.name).toEqual("created");
      expect(channels.store.get(key)?.leaseholder).toEqual(leaseholder);
    });

    it("should read the channel from the Core before the client knows its node", async () => {
      const { stream, channels } = await createStreamedClient({
        host: null,
        stored: [{ ...RENAMED, key: CREATED_KEY, name: "created", leaseholder: 2 }],
      });
      stream.push(createdFrame(1));
      await expect.poll(() => channels.store.get(CREATED_KEY)?.leaseholder).toEqual(2);
    });

    it("should keep the leaseholder of a cached channel", async () => {
      const { stream, channels } = await createStreamedClient({ host: 2 });
      stream.push(createdFrame(1, { ...CREATED, key: RENAMED.key }));
      await expect.poll(() => channels.store.get(RENAMED.key)?.name).toEqual("created");
      expect(channels.store.get(RENAMED.key)?.leaseholder).toEqual(RENAMED.leaseholder);
    });

    it.each([
      ["share a virtual channel", true, control.Concurrency.shared],
      ["not share a stored channel", false, control.Concurrency.exclusive],
    ])("should %s between writers", async (_, virtual, concurrency) => {
      const { stream, channels } = await createStreamedClient();
      stream.push(createdFrame(1, { ...CREATED, virtual }));
      await expect.poll(() => channels.store.get(CREATED_KEY)?.name).toEqual("created");
      expect(channels.store.get(CREATED_KEY)?.concurrency).toEqual(concurrency);
    });

    it("should cache the origin of a channel that is a copy", async () => {
      const { stream, channels } = await createStreamedClient();
      const origin = { core: G1, channel: 7, reduced: false };
      stream.push(createdFrame(1, { ...CREATED, origin }));
      await expect.poll(() => channels.store.get(CREATED_KEY)?.origin).toEqual(origin);
      expect(channels.store.get(CREATED_KEY)?.payload.origin).toEqual(origin);
    });

    it("should give a copy the units of its origin and keep its own entries", async () => {
      const { stream, channels } = await createStreamedClient();
      stream.push(
        createdFrame(1, {
          ...CREATED,
          origin: { core: G1, channel: 7, reduced: false },
          unit: 2,
          units: { 1: "V", 2: "bar" },
        }),
      );
      await expect.poll(() => channels.store.get(CREATED_KEY)?.unit).toEqual("bar");
      stream.push(
        new framer.Frame({
          [channel.ACTION_CHANNEL_NAME]: new Series([
            {
              key: CREATED_KEY,
              dispatchKey: "mirror-2",
              seq: 2,
              actions: [
                { type: "mirror_units", mirrorUnits: { unit: 1, units: { 1: "psi" } } },
              ],
            },
          ]),
        }),
      );
      await expect.poll(() => channels.store.get(CREATED_KEY)?.unit).toEqual("psi");
      expect(channels.store.get(CREATED_KEY)?.unitKey).toEqual(1);
      expect(channels.store.get(CREATED_KEY)?.units).toEqual({ 1: "psi", 2: "bar" });
    });

    it("should cache that a copy holds averages, once a change says so", async () => {
      const { stream, channels } = await createStreamedClient();
      const origin = { core: G1, channel: 7, reduced: false };
      const cached = () => channels.store.get(CREATED_KEY)?.origin;
      stream.push(createdFrame(1, { ...CREATED, origin }));
      await expect.poll(cached).toEqual(origin);
      stream.push(
        new framer.Frame({
          [channel.ACTION_CHANNEL_NAME]: new Series([
            {
              key: CREATED_KEY,
              dispatchKey: "reduce",
              seq: 2,
              actions: [channel.set({ path: ["origin", "reduced"], value: true })],
            },
          ]),
        }),
      );
      await expect.poll(cached).toEqual({ ...origin, reduced: true });
      expect(channels.store.get(CREATED_KEY)?.payload.origin?.reduced).toBe(true);
    });

    it("should add only the copies from a Core to a list of its copies", async () => {
      const { stream, channels } = await createStreamedClient({
        retrieve: async () => [],
      });
      const watch = channels.watch({ originCore: G1 });
      onTestFinished(watch.onChange(() => {}));
      expect((await watch.retrieve()).records).toEqual([]);
      const key = channel.keyZ.parse((3 << 20) | 8);
      const origin = { core: G1, channel: 7, reduced: false };
      stream.push(createdFrame(1, CREATED));
      stream.push(createdFrame(2, { ...CREATED, key, name: "copy", origin }));
      await expect
        .poll(() => watch.getCached()?.records.map((c) => c.key))
        .toEqual([key]);
    });

    it("should cache a channel whose stored form holds the internal flag of a 0.62 Core", async () => {
      const { stream, channels } = await createStreamedClient();
      stream.push(
        new framer.Frame({
          [channel.ACTION_CHANNEL_NAME]: new Series([
            {
              key: CREATED_KEY,
              dispatchKey: "create-legacy",
              seq: 1,
              actions: [
                {
                  type: "create",
                  create: { channel: { ...CREATED, internal: false } },
                },
              ],
            },
          ]),
        }),
      );
      await expect.poll(() => channels.store.get(CREATED_KEY)?.name).toEqual("created");
    });

    it("should keep a fetched channel when its create echoes late", async () => {
      const fetched: channel.Payload = {
        ...RENAMED,
        key: CREATED_KEY,
        name: CREATED.name,
        virtual: CREATED.virtual,
      };
      const { stream, channels } = await createStreamedClient({ stored: [fetched] });
      await channels.retrieve(CREATED_KEY);
      const before = channels.store.get(CREATED_KEY);
      expect(before).toBeDefined();
      stream.push(createdFrame(1));
      stream.push(
        new framer.Frame({
          [channel.DELETE_CHANNEL_NAME]: new Series({
            data: new Uint32Array([SENTINEL.key]),
          }),
        }),
      );
      await expect.poll(() => channels.store.has(SENTINEL.key)).toBe(false);
      expect(channels.store.get(CREATED_KEY) === before).toBe(true);
    });

    it("should keep the cached channel when its create echoes again during a refused dispatch", async () => {
      const answered = Promise.withResolvers<void>();
      const { stream, channels } = await createStreamedClient({
        answered: answered.promise,
      });
      stream.push(createdFrame(1));
      await expect.poll(() => channels.store.has(CREATED_KEY)).toBe(true);
      const before = channels.store.get(CREATED_KEY);
      const sent = channels.dispatch(CREATED_KEY, channel.rename({ name: "second" }));
      stream.push(createdFrame(2));
      stream.push(
        new framer.Frame({
          [channel.DELETE_CHANNEL_NAME]: new Series({
            data: new Uint32Array([SENTINEL.key]),
          }),
        }),
      );
      await expect.poll(() => channels.store.has(SENTINEL.key)).toBe(false);
      answered.reject(new Error("refused"));
      await expect(sent).rejects.toThrow("refused");
      expect(channels.store.get(CREATED_KEY) === before).toBe(true);
    });
  });
});
