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
  type record,
  Series,
  sleep,
  TimeSpan,
} from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import {
  AccessDeniedError,
  DisconnectedError,
  MissingCredentialsError,
  NotFoundError,
} from "@/index";
import { query } from "@/query";

interface Doc extends record.Keyed<string> {
  key: string;
  name: string;
}

class MockStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  keys: channel.Key[] = [];
  private readonly frames: framer.Frame[];
  private done = false;
  private dropped = false;

  constructor(frames: framer.Frame[] = []) {
    this.frames = [...frames];
  }

  async update(): Promise<void> {}

  close(): void {
    this.done = true;
  }

  /** Delivers the frame after the frames already queued. */
  push(frame: framer.Frame): void {
    this.frames.push(frame);
  }

  /** Fails the read after the queued frames, forcing a reopen. */
  drop(): void {
    this.dropped = true;
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    // Block until closed so the read loop stays alive like a real stream.
    while (true) {
      const fr = this.frames.shift();
      if (fr != null) return { done: false, value: fr };
      if (this.dropped) throw new Error("conn dropped");
      if (this.done) return { done: true, value: undefined };
      await sleep.sleep(TimeSpan.milliseconds(5));
    }
  }

  async read(): Promise<framer.Frame> {
    const res = await this.next();
    if (res.done) throw new EOF();
    return res.value;
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }
}

const makeEngine = (openStreamer?: framer.StreamOpener, retry?: breaker.Config) =>
  new query.Cache({
    openStreamer: openStreamer ?? (async () => new MockStreamer()),
    // near-zero backoff so forced reopens land within poll timeouts
    breaker: { baseInterval: TimeSpan.milliseconds(1), ...retry },
    onError: vi.fn(),
  });

// Builds a single-doc query whose fetch stores the doc under the name in source.
const createNamedDocs = (cache: query.Cache) => {
  const table = cache.createTable<string, Doc>({ name: "docs" });
  const source = { name: "first" };
  const fetch = vi.fn(async (key: string) => {
    table.set(key, { key, name: source.name });
    return [key];
  });
  const space = cache.queries<string, Doc, string, Doc>({
    name: "docs",
    table,
    fetch,
    compose: (records) => mustAt(records, 0),
    keyOf: (query) => query,
    single: true,
  });
  return { source, fetch, space };
};

// Fails on every read with a non-EOF error, forcing a reopen.
const failingStreamer = (): framer.Streamer => ({
  keys: [],
  update: async () => {},
  close: () => {},
  [Symbol.dispose]: () => {},
  [Symbol.asyncDispose]: async () => {},
  next: async () => {
    throw new Error("conn dropped");
  },
  read: async () => {
    throw new Error("conn dropped");
  },
  [Symbol.asyncIterator]() {
    return this as AsyncIterator<framer.Frame>;
  },
});

/** Delivers one final frame only after close is requested, then ends. */
const lateFrameStreamer = (frame: framer.Frame): framer.Streamer => {
  let closed = false;
  let emitted = false;
  const next = async (): Promise<IteratorResult<framer.Frame>> => {
    await vi.waitFor(() => expect(closed).toBe(true), { timeout: 10_000, interval: 2 });
    if (emitted) return { done: true, value: undefined };
    emitted = true;
    return { done: false, value: frame };
  };
  return {
    keys: [],
    update: async () => {},
    close: () => {
      closed = true;
    },
    [Symbol.dispose]: () => {
      closed = true;
    },
    [Symbol.asyncDispose]: async () => {
      closed = true;
    },
    next,
    read: async () => {
      const res = await next();
      if (res.done) throw new EOF();
      return res.value;
    },
    [Symbol.asyncIterator]() {
      return this as AsyncIterator<framer.Frame>;
    },
  };
};

/** An engine whose first stream drops immediately, forcing one reopen. */
const makeReopeningEngine = () => {
  let opens = 0;
  return makeEngine(async (): Promise<framer.Streamer> => {
    opens++;
    if (opens === 1) return failingStreamer();
    return new MockStreamer();
  });
};

describe("Cache", () => {
  describe("detached (null openStreamer)", () => {
    it("creates purely local tables", () => {
      const cache = new query.Cache({ openStreamer: null });
      const table = cache.createTable<string, number>({ name: "docs" });
      table.set("a", 1);
      expect(table.get("a")).toEqual(1);
    });

    it("keeps ensureStreaming a no-op and stays at epoch 0", async () => {
      const cache = new query.Cache({ openStreamer: null });
      cache.createTable<string, number>({ name: "docs" });
      await cache.ensureStreaming();
      expect(cache.epoch).toEqual(0);
      expect(cache.live).toBe(false);
      const late = () => cache.createTable({ name: "late" });
      expect(late).not.toThrow();
      await cache.close();
    });

    it("refetches subscribed answers, as nothing keeps them current", async () => {
      const cache = new query.Cache({ openStreamer: null, onError: vi.fn() });
      const { source, fetch, space } = createNamedDocs(cache);
      const detach = space.onChange("k1", vi.fn());
      await expect(space.retrieve("k1")).resolves.toEqual({ key: "k1", name: "first" });
      source.name = "second";
      await expect(space.retrieve("k1")).resolves.toEqual({
        key: "k1",
        name: "second",
      });
      expect(fetch).toHaveBeenCalledTimes(2);
      detach();
      await cache.close();
    });
  });

  describe("onRecordChange", () => {
    it("should give the key of each record that changes in any table", () => {
      const cache = makeEngine();
      const docs = cache.createTable<string, Doc>({ name: "docs" });
      const counts = cache.createTable<number, number>({ name: "counts" });
      const changed: unknown[] = [];
      const stop = cache.onRecordChange((key) => changed.push(key));
      docs.set("a", { key: "a", name: "first" });
      counts.set(7, 1);
      docs.delete("a");
      expect(changed).toEqual(["a", 7, "a"]);
      stop();
      counts.set(7, 2);
      expect(changed).toHaveLength(3);
    });

    it("should report a table that is created after the subscription", () => {
      const cache = makeEngine();
      const handler = vi.fn();
      cache.onRecordChange(handler);
      const docs = cache.createTable<string, Doc>({ name: "docs" });
      docs.set("a", { key: "a", name: "first" });
      expect(handler).toHaveBeenCalledExactlyOnceWith("a");
    });

    it("should leave out a record that a fetch finds", async () => {
      const cache = makeEngine();
      const docs = cache.createTable<string, Doc>({
        name: "docs",
        fetch: async (keys) => keys.map((key) => ({ key, name: "found" })),
      });
      const handler = vi.fn();
      cache.onRecordChange(handler);
      await docs.retrieve(["a"]);
      expect(docs.has("a")).toBe(true);
      expect(handler).not.toHaveBeenCalled();
    });
  });

  describe("createTable", () => {
    it("returns a live table owned by the cache", () => {
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs" });
      table.set("k1", { key: "k1", name: "a" });
      expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
    });

    it("throws when creating a table after streaming has started", async () => {
      const cache = makeEngine();
      cache.createTable({ name: "docs" });
      await cache.ensureStreaming();
      expect(() => cache.createTable({ name: "late" })).toThrow("after streaming");
      await cache.close();
    });

    it("throws when registering a reaction after streaming has started", async () => {
      const cache = makeEngine();
      cache.createTable({ name: "docs" });
      await cache.ensureStreaming();
      expect(() =>
        cache.listen({
          channel: "late",
          records: "documents",
          schema: z.string(),
          onChange: vi.fn(),
        }),
      ).toThrow("after streaming");
      await cache.close();
    });

    it("silences sets whose value equals the cached entry", () => {
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs" });
      const listener = vi.fn();
      table.subscribe(listener);
      table.set("k1", { key: "k1", name: "a" });
      expect(listener).toHaveBeenCalledTimes(1);
      table.set("k1", { key: "k1", name: "a" });
      expect(listener).toHaveBeenCalledTimes(1);
      table.set("k1", { key: "k1", name: "b" });
      expect(listener).toHaveBeenCalledTimes(2);
    });

    it("respects a custom equal override from the table config", () => {
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({
        name: "docs",
        equal: (a, b) => a.name.toLowerCase() === b.name.toLowerCase(),
      });
      const listener = vi.fn();
      table.subscribe(listener);
      table.set("k1", { key: "k1", name: "A" });
      table.set("k1", { key: "k1", name: "a" });
      expect(listener).toHaveBeenCalledTimes(1);
    });
  });

  describe("inlineDeleted", () => {
    const setup = () => {
      const cache = makeEngine();
      const styles = cache.createTable<string, Doc>({
        name: "styles",
        inline: ({ name }) => ({ value: { type: "fixed", name }, project: undefined }),
      });
      const docs = cache.createTable<string, Doc>({ name: "docs" });
      for (const table of [styles, docs]) {
        table.set("deleted", { key: "deleted", name: "Heading" });
        table.set("live", { key: "live", name: "Note" });
      }
      return { cache, styles, docs };
    };
    const named = (key: string) => ({ type: "named", key });
    const fixed = { type: "fixed", name: "Heading" };

    it("should replace each reference to a deleted record, at any depth", () => {
      const { cache, styles } = setup();
      styles.delete("deleted");
      const live = { style: named("live") };
      const value = [{ title: { style: named("deleted") }, axes: [live] }, live];
      const inlined = cache.inlineDeleted(value);
      expect(inlined).toEqual([{ title: { style: fixed }, axes: [live] }, live]);
      expect(inlined[1]).toBe(live);
      expect(value[0]).toEqual({ title: { style: named("deleted") }, axes: [live] });
    });

    it("should return the value itself when no record in it is deleted", () => {
      const { cache } = setup();
      const value = [{ style: named("deleted"), at: TimeSpan.seconds(1), n: null }];
      expect(cache.inlineDeleted(value)).toBe(value);
    });

    it("should leave a reference to a deleted record of a table without inline", () => {
      const { cache, docs } = setup();
      docs.delete("deleted");
      const value = named("deleted");
      expect(cache.inlineDeleted(value)).toBe(value);
    });
  });

  describe("references", () => {
    interface Shared extends Doc {
      project?: string;
    }

    const named = (key: string) => ({ type: "named", key });

    const setup = () => {
      const cache = makeEngine();
      const createShared = (name: string, field: string) =>
        cache.createTable<string, Shared>({
          name,
          inline: ({ name, project }) => ({
            value: { type: "fixed", [field]: name },
            project,
          }),
        });
      const colors = createShared("colors", "value");
      const styles = createShared("styles", "size");
      for (const [table, kind] of [
        [colors, "color"],
        [styles, "style"],
      ] as const) {
        table.set(`${kind}-global`, { key: `${kind}-global`, name: "Global" });
        table.set(`${kind}-of-a`, {
          key: `${kind}-of-a`,
          name: "Of A",
          project: "a",
        });
        table.set(`${kind}-deleted`, { key: `${kind}-deleted`, name: "Deleted" });
        table.delete(`${kind}-deleted`);
      }
      return cache;
    };

    describe.each([
      { kind: "color", field: "value" },
      { kind: "style", field: "size" },
    ])("to a $kind", ({ kind, field }) => {
      const fixed = (value: string) => ({ type: "fixed", [field]: value });
      const carried = { [`${kind}-elsewhere`]: fixed("Carried") };

      it.each([
        {
          name: "keep a reference to a global record",
          key: "global",
          project: "b",
          expected: named(`${kind}-global`),
        },
        {
          name: "keep a reference to a record of the same project",
          key: "of-a",
          project: "a",
          expected: named(`${kind}-of-a`),
        },
        {
          name: "inline a record of another project",
          key: "of-a",
          project: "b",
          expected: fixed("Of A"),
        },
        {
          name: "inline a record of a project for a document with none",
          key: "of-a",
          project: undefined,
          expected: fixed("Of A"),
        },
        {
          name: "inline a deleted record",
          key: "deleted",
          project: "a",
          expected: fixed("Deleted"),
        },
        {
          name: "inline what the copy carries for a record of another Core",
          key: "elsewhere",
          project: "a",
          expected: fixed("Carried"),
        },
        {
          name: "take out a reference that nothing knows",
          key: "unknown",
          project: "a",
          expected: undefined,
        },
      ])("should $name", async ({ key, project, expected }) => {
        const value = [{ look: named(`${kind}-${key}`), width: 2 }];
        const fitted = await setup().fit(value, project, carried);
        expect(fitted).toEqual([{ look: expected, width: 2 }]);
      });

      it("should prefer the last value it held over what the copy carries", async () => {
        const key = `${kind}-deleted`;
        const inlines = { [key]: fixed("Older") };
        expect(await setup().fit(named(key), "a", inlines)).toEqual(fixed("Deleted"));
      });
    });

    it("should return the value itself when the document can hold all of it", async () => {
      const value = [{ fill: named("color-global"), style: named("style-of-a") }];
      expect(await setup().fit(value, "a")).toBe(value);
    });

    describe("to a record that the client does not hold", () => {
      const fixed = (value: string) => ({ type: "fixed", value });
      const inlines = { global: fixed("Carried"), "of-b": fixed("Carried") };

      type Fetch = (keys: string[]) => Promise<Shared[]>;

      const setupFetch = (...fetches: Fetch[]) => {
        const cache = makeEngine();
        for (const [i, fetch] of fetches.entries())
          cache.createTable<string, Shared>({
            name: `shared-${i}`,
            fetch,
            inline: ({ name, project }) => ({ value: fixed(name), project }),
          });
        return cache;
      };

      it("should ask the Core for it, in each table", async () => {
        const cache = setupFetch(
          async () => [
            { key: "global", name: "Global" },
            { key: "color-of-a", name: "Color of A", project: "a" },
            { key: "of-b", name: "Of B", project: "b" },
          ],
          async () => [{ key: "style-of-a", name: "Style of A", project: "a" }],
        );
        const own = [named("global"), named("color-of-a"), named("style-of-a")];
        const value = [...own, named("of-b"), named("unknown")];
        const fitted = await cache.fit(value, "a", inlines);
        expect(fitted).toEqual([...own, fixed("Of B"), undefined]);
      });

      it("should ask only once for a record that the Core gives", async () => {
        const fetch = vi.fn(async () => [{ key: "global", name: "Global" }]);
        const cache = setupFetch(fetch);
        const value = [named("global"), named("global")];
        expect(await cache.fit(value)).toBe(value);
        expect(await cache.fit(value)).toBe(value);
        expect(fetch).toHaveBeenCalledOnce();
      });

      it("should inline what the copy carries when the caller cannot read it", async () => {
        const cache = setupFetch(async (keys) => {
          if (keys.includes("of-b")) throw new AccessDeniedError("denied");
          return [{ key: "global", name: "Global" }];
        });
        const value = [named("global"), named("of-b")];
        expect(await cache.fit(value, "a", inlines)).toEqual([
          named("global"),
          fixed("Carried"),
        ]);
      });

      it("should fail when the request fails", async () => {
        const cache = setupFetch(async () => {
          throw new Unreachable();
        });
        await expect(cache.fit(named("global"), "a", inlines)).rejects.toThrow(
          Unreachable,
        );
      });
    });

    it("should collect what replaces each reference that it knows", () => {
      const value = {
        fill: named("color-of-a"),
        labels: [{ style: named("style-deleted") }, { style: named("style-unknown") }],
      };
      expect(setup().inlinesIn(value)).toEqual({
        "color-of-a": { type: "fixed", value: "Of A" },
        "style-deleted": { type: "fixed", size: "Deleted" },
      });
    });
  });

  describe("close", () => {
    const setup = (fetch: (keys: string[]) => Promise<Doc[]>) => {
      const onError = vi.fn();
      const cache = new query.Cache({ openStreamer: null, onError });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      return { cache, onError, table };
    };

    it("should reject a table fetch that is running", async () => {
      const held = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async () => await held.promise);
      const { cache, table } = setup(fetch);
      const retrieved = table.retrieve(["k1"]);
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      await cache.close();
      await expect(retrieved).rejects.toThrow(DisconnectedError);
    });

    it("should not send a table fetch that is still queued", async () => {
      const fetch = vi.fn(async (): Promise<Doc[]> => []);
      const { cache, table } = setup(fetch);
      const retrieved = table.retrieve(["k1"]);
      await cache.close();
      await expect(retrieved).rejects.toThrow(DisconnectedError);
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should not report a restore fetch that fails after the close", async () => {
      const held = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async () => await held.promise);
      const { cache, onError, table } = setup(fetch);
      table.set("k1", { key: "k1", name: "a" });
      table.delete("k1")();
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      await cache.close();
      held.reject(new Error("no credentials"));
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(onError).not.toHaveBeenCalled();
    });

    it("should reject a table fetch that starts after the close", async () => {
      const fetch = vi.fn(async (): Promise<Doc[]> => []);
      const { cache, table } = setup(fetch);
      await cache.close();
      await expect(table.retrieve(["k1"])).rejects.toThrow(DisconnectedError);
      expect(fetch).not.toHaveBeenCalled();
    });

    it("should not report a restore fetch that starts after the close", async () => {
      const fetch = vi.fn(async (): Promise<Doc[]> => []);
      const { cache, onError, table } = setup(fetch);
      table.set("k1", { key: "k1", name: "a" });
      const rollback = table.delete("k1");
      await cache.close();
      rollback();
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).not.toHaveBeenCalled();
      expect(onError).not.toHaveBeenCalled();
    });

    it("should not refetch per caller after a batch fails on a close", async () => {
      const held = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async () => await held.promise);
      const { cache, table } = setup(fetch);
      const retrieves = [table.retrieve(["k1"]), table.retrieve(["k2"])];
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      await cache.close();
      held.reject(new NotFoundError("gone"));
      await Promise.allSettled(retrieves);
      await sleep.sleep(TimeSpan.milliseconds(30));
      expect(fetch).toHaveBeenCalledTimes(1);
    });

    it("should keep the failure of a fetch that ends a reconcile", async () => {
      const held = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async () => await held.promise);
      const { cache, table } = setup(fetch);
      table.set("k1", { key: "k1", name: "a" });
      const reconciled = table.reconcile();
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      await cache.close();
      const failure = new Error("no credentials");
      const rejected = expect(reconciled).rejects.toMatchObject({ cause: failure });
      held.reject(failure);
      await rejected;
    });

    describe("with a reconcile running", () => {
      const setupReconcile = async () => {
        const held = Promise.withResolvers<Doc[]>();
        const fetch = vi.fn(async () => await held.promise);
        const first = new MockStreamer();
        let opens = 0;
        const onError = vi.fn();
        const cache = new query.Cache({
          openStreamer: async () => (opens++ === 0 ? first : new MockStreamer()),
          breaker: { baseInterval: TimeSpan.milliseconds(1) },
          onError,
        });
        const table = cache.createTable<string, Doc>({ name: "docs", fetch });
        table.set("k1", { key: "k1", name: "a" });
        table.set("k2", { key: "k2", name: "b" });
        await cache.ensureStreaming();
        first.drop();
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        await cache.close();
        return { fetch, held, onError, table };
      };

      it("should not report a fetch that fails", async () => {
        const { held, onError } = await setupReconcile();
        held.reject(new Error("no credentials"));
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(onError).not.toHaveBeenCalled();
      });

      it("should not split the keys of a fetch that finds none", async () => {
        const { fetch, held, onError } = await setupReconcile();
        held.reject(new NotFoundError("gone"));
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(fetch).toHaveBeenCalledTimes(1);
        expect(onError).not.toHaveBeenCalled();
      });

      it("should not apply a fetch that succeeds", async () => {
        const { held, table } = await setupReconcile();
        held.resolve([]);
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
        expect(table.get("k2")).toEqual({ key: "k2", name: "b" });
      });
    });

    describe("with an answer fetch running", () => {
      const setupAnswer = async () => {
        const held = Promise.withResolvers<Doc[]>();
        const fetch = vi.fn(async () => await held.promise);
        const { cache, onError, table } = setup(fetch);
        const space = cache.queries<string, Doc, string, Doc>({
          name: "docs",
          table,
          fetch: async (key) =>
            (await table.retrieve([key], { refresh: true })).map((doc) => doc.key),
          compose: (records) => mustAt(records, 0),
          keyOf: (query) => query,
          single: true,
          covers: (record) => record.name !== "partial",
        });
        table.set("k1", { key: "k1", name: "partial" });
        space.onChange("k1", vi.fn());
        await expect.poll(() => fetch.mock.calls.length).toBe(1);
        return { cache, held, onError };
      };

      it("should not report the close", async () => {
        const { cache, onError } = await setupAnswer();
        await cache.close();
        await sleep.sleep(TimeSpan.milliseconds(30));
        expect(onError).not.toHaveBeenCalled();
      });

      it("should report a failure before the close", async () => {
        const { cache, held, onError } = await setupAnswer();
        vi.useFakeTimers();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        held.reject(new Error("connection dropped"));
        // The report waits for the three retries, 1 s, 2 s, and 4 s apart.
        await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1 + 2 + 4 + 1).milliseconds);
        expect(onError).toHaveBeenCalledOnce();
        expect(mustAt(onError.mock.calls, 0)[0]).toMatchObject({
          message: "Failed to keep a view current",
          subject: "Docs",
          description:
            "Views of docs may show old data until it changes again. Reload the " +
            "window to fetch it again.",
        });
        await cache.close();
      });
    });

    it("should keep the entries of a closed table", async () => {
      const { cache, table } = setup(async () => []);
      table.set("k1", { key: "k1", name: "a" });
      await cache.close();
      expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
    });
  });

  describe("lazy streaming and epochs", () => {
    it("does not open the stream until ensureStreaming is called", async () => {
      const opener = vi.fn(async () => new MockStreamer());
      const cache = makeEngine(opener);
      cache.createTable({ name: "docs" });
      expect(opener).not.toHaveBeenCalled();
      expect(cache.epoch).toBe(0);
      await cache.ensureStreaming();
      expect(opener).toHaveBeenCalledTimes(1);
      expect(cache.epoch).toBe(1);
      await cache.close();
    });

    it("opens the stream once across concurrent ensureStreaming calls", async () => {
      const opener = vi.fn(async () => new MockStreamer());
      const cache = makeEngine(opener);
      await Promise.all([
        cache.ensureStreaming(),
        cache.ensureStreaming(),
        cache.ensureStreaming(),
      ]);
      expect(opener).toHaveBeenCalledTimes(1);
      expect(cache.epoch).toBe(1);
      await cache.close();
    });

    it("notifies epoch listeners on first open", async () => {
      const cache = makeEngine();
      const epochs: number[] = [];
      cache.onEpoch((epoch) => epochs.push(epoch));
      await cache.ensureStreaming();
      expect(epochs).toEqual([1]);
      await cache.close();
    });

    it("reconciles records fetched before the first open", async () => {
      let name = "stale";
      const fetch = vi.fn(async (keys: string[]) => keys.map((key) => ({ key, name })));
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      expect(await table.retrieve(["k1"])).toEqual([{ key: "k1", name: "stale" }]);
      name = "fresh";
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "fresh" });
      expect(await table.retrieve(["k1"])).toEqual([{ key: "k1", name: "fresh" }]);
      await cache.close();
    });

    it("refetches the keys of a fetch in flight when the stream opens", async () => {
      let name = "stale";
      const { promise: released, resolve: release } = Promise.withResolvers<void>();
      const fetch = vi.fn(async (keys: string[]) => {
        const fetched = keys.map((key) => ({ key, name }));
        if (fetch.mock.calls.length === 1) await released;
        return fetched;
      });
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      const retrieved = table.retrieve(["k1"]);
      await expect.poll(() => fetch).toHaveBeenCalledTimes(1);
      name = "fresh";
      await cache.ensureStreaming();
      release();
      await retrieved;
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "fresh" });
      await cache.close();
    });

    it("routes streamed changes into the table via a declared set listener", async () => {
      const schema = z.object({ key: z.string(), name: z.string() });
      const opener = async () =>
        new MockStreamer([
          new framer.Frame({ docs_set: new Series([{ key: "k1", name: "remote" }]) }),
        ]);
      const cache = makeEngine(opener);
      const table = cache.createTable<string, Doc>({
        name: "docs",
        listen: [query.createSetListener("docs_set", schema)],
      });
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "remote" });
      await cache.close();
    });

    it("routes streamed deletions via a declared delete listener", async () => {
      const opener = async () =>
        new MockStreamer([new framer.Frame({ docs_delete: new Series(["k1"]) })]);
      const cache = makeEngine(opener);
      const table = cache.createTable<string, Doc>({
        name: "docs",
        listen: [query.createDeleteListener("docs_delete", z.string())],
      });
      table.set("k1", { key: "k1", name: "a" });
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toBeUndefined();
      await cache.close();
    });

    it("keeps a deleted key deleted when its earlier set streams late", async () => {
      const schema = z.object({ key: z.string(), name: z.string() });
      const streamer = new MockStreamer();
      const cache = makeEngine(async () => streamer);
      const table = cache.createTable<string, Doc>({
        name: "docs",
        fetch: async () => [],
        listen: [
          query.createSetListener("docs_set", schema),
          query.createDeleteListener("docs_delete", z.string()),
        ],
      });
      await cache.ensureStreaming();
      table.set("k1", { key: "k1", name: "a" });
      table.delete("k1");
      const subscriber = vi.fn();
      table.subscribe(subscriber);
      streamer.push(
        new framer.Frame({ docs_set: new Series([{ key: "k1", name: "a" }]) }),
      );
      streamer.push(new framer.Frame({ docs_delete: new Series(["k1"]) }));
      await expect.poll(() => subscriber.mock.calls.length).toBe(1);
      expect(subscriber.mock.calls).toEqual([[{ variant: "delete", key: "k1" }]]);
      expect(table.status("k1")).toBe("tombstoned");
      await cache.close();
    });

    it("applies streamed sets to keys deleted before the stream opens", async () => {
      const schema = z.object({ key: z.string(), name: z.string() });
      const cache = makeEngine(
        async () =>
          new MockStreamer([
            new framer.Frame({ docs_set: new Series([{ key: "k1", name: "b" }]) }),
          ]),
      );
      const table = cache.createTable<string, Doc>({
        name: "docs",
        fetch: async () => [],
        listen: [
          query.createSetListener("docs_set", schema),
          query.createDeleteListener("docs_delete", z.string()),
        ],
      });
      table.set("k1", { key: "k1", name: "a" });
      table.delete("k1");
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "b" });
      await cache.close();
    });

    it("refetches announced keys via a declared fetch listener", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((k) => ({ key: k, name: `${k}-fresh` })),
      );
      const opener = async () =>
        new MockStreamer([new framer.Frame({ docs_set: new Series(["k1"]) })]);
      const cache = makeEngine(opener);
      const table = cache.createTable<string, Doc>({
        name: "docs",
        fetch,
        listen: [query.createFetchListener("docs_set", z.string())],
      });
      table.set("k1", { key: "k1", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "k1-fresh" });
      expect(fetch).toHaveBeenCalledWith(["k1"]);
      await cache.close();
    });

    it("ignores an announced key the table does not hold", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((k) => ({ key: k, name: `${k}-fresh` })),
      );
      const opener = async () =>
        new MockStreamer([new framer.Frame({ docs_set: new Series(["k2", "k1"]) })]);
      const cache = makeEngine(opener);
      const table = cache.createTable<string, Doc>({
        name: "docs",
        fetch,
        listen: [query.createFetchListener("docs_set", z.string())],
      });
      table.set("k1", { key: "k1", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "k1-fresh" });
      expect(fetch.mock.calls).toEqual([[["k1"]]]);
      expect(table.has("k2")).toBe(false);
      await cache.close();
    });

    it("delivers channel reactions registered via listen", async () => {
      const opener = async () =>
        new MockStreamer([new framer.Frame({ commands: new Series(["start"]) })]);
      const cache = makeEngine(opener);
      const onChange = vi.fn();
      cache.listen({
        channel: "commands",
        records: "documents",
        schema: z.string(),
        onChange,
      });
      await cache.ensureStreaming();
      await expect.poll(() => onChange.mock.calls.length).toBe(1);
      expect(onChange).toHaveBeenCalledWith(["start"]);
      await cache.close();
    });

    it("bumps the epoch and reconciles after a stream reopen", async () => {
      const fetch = vi.fn(async (keys: string[]) =>
        keys.filter((k) => k !== "gone").map((k) => ({ key: k, name: `${k}-fresh` })),
      );
      const cache = makeReopeningEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set([
        { key: "kept", name: "stale" },
        { key: "gone", name: "deleted-on-server" },
      ]);
      const epochs: number[] = [];
      cache.onEpoch((epoch) => epochs.push(epoch));
      await cache.ensureStreaming();
      await expect.poll(() => cache.epoch).toBe(2);
      expect(epochs).toEqual([1, 2]);
      await expect.poll(() => fetch.mock.calls.length).toBeGreaterThan(0);
      expect(fetch).toHaveBeenCalledWith(["kept", "gone"]);
      await expect.poll(() => table.status("gone")).toBe("tombstoned");
      expect(table.getTombstone("gone")?.corpse).toEqual({
        key: "gone",
        name: "deleted-on-server",
      });
      expect(table.get("kept")).toEqual({ key: "kept", name: "kept-fresh" });
      await cache.close();
    });
  });

  describe("missed changes", () => {
    // Opens one MockStreamer and keeps the onMissed hook the cache handed it.
    const missingOpener = () => {
      const state: { opens: number; onMissed?: () => void } = { opens: 0 };
      const opener: framer.StreamOpener = async (config) => {
        state.opens++;
        if (typeof config === "object" && "onMissed" in config)
          state.onMissed = config.onMissed;
        return new MockStreamer();
      };
      return { state, opener };
    };

    it("reconciles without reopening the stream", async () => {
      const { state, opener } = missingOpener();
      const cache = makeEngine(opener);
      let name = "first";
      const fetch = vi.fn(async (keys: string[]) => keys.map((key) => ({ key, name })));
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      const missed = vi.fn();
      cache.onMissed(missed);
      name = "fresh";
      state.onMissed?.();
      // The stream stays open, so the epoch holds.
      expect(cache.epoch).toBe(1);
      expect(missed).toHaveBeenCalledTimes(1);
      await expect.poll(() => table.get("k")).toEqual({ key: "k", name: "fresh" });
      expect(state.opens).toBe(1);
      expect(cache.live).toBe(true);
      await cache.close();
    });

    it("should be current only once each reconcile ends", async () => {
      const { state, opener } = missingOpener();
      const cache = makeEngine(opener);
      let gate = Promise.withResolvers<void>();
      const fetch = vi.fn(async (keys: string[]) => {
        await gate.promise;
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      expect(cache.live).toBe(true);
      expect(cache.current).toBe(false);
      gate.resolve();
      await expect.poll(() => cache.current).toBe(true);
      gate = Promise.withResolvers<void>();
      state.onMissed?.();
      expect(cache.current).toBe(false);
      gate.resolve();
      await expect.poll(() => cache.current).toBe(true);
      await cache.close();
    });

    it("should reconcile again after a failed reconcile until one succeeds", async () => {
      const cache = makeEngine();
      let refusals = 1;
      const fetch = vi.fn(async (keys: string[]) => {
        if (refusals-- > 0) throw new Error("refused");
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => cache.current).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(2);
      expect(table.get("k")).toEqual({ key: "k", name: "fresh" });
      await cache.close();
    });

    it("should stay behind once its reconcile retries run out until one succeeds", async () => {
      const { state, opener } = missingOpener();
      const cache = makeEngine(opener, { maxRetries: 2 });
      let refused = true;
      const fetch = vi.fn(async (keys: string[]) => {
        if (refused) throw new Error("refused");
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => fetch.mock.calls.length).toBe(3);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(fetch).toHaveBeenCalledTimes(3);
      expect(cache.onError).toHaveBeenCalledTimes(3);
      expect(cache.current).toBe(false);
      refused = false;
      state.onMissed?.();
      await expect.poll(() => cache.current).toBe(true);
      await cache.close();
    });

    it("should restore its reconcile retries once a reconcile succeeds", async () => {
      const { state, opener } = missingOpener();
      const cache = makeEngine(opener, { maxRetries: 1 });
      let refusals = 1;
      const fetch = vi.fn(async (keys: string[]) => {
        if (refusals-- > 0) throw new Error("refused");
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => cache.current).toBe(true);
      refusals = 1;
      state.onMissed?.();
      await expect.poll(() => cache.current).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(4);
      await cache.close();
    });

    it("should restore its reconcile retries once the stream reopens", async () => {
      const streams: MockStreamer[] = [];
      const cache = makeEngine(
        async () => {
          const stream = new MockStreamer();
          streams.push(stream);
          return stream;
        },
        { maxRetries: 1 },
      );
      let refusals = 2;
      const fetch = vi.fn(async (keys: string[]) => {
        if (refusals-- > 0) throw new Error("refused");
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      refusals = 1;
      mustAt(streams, 0).drop();
      await expect.poll(() => cache.epoch).toBe(2);
      await expect.poll(() => cache.current).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(4);
      await cache.close();
    });

    it("should not be current while epoch listeners run", async () => {
      const cache = makeEngine();
      const seen: boolean[] = [];
      cache.onEpoch(() => seen.push(cache.current));
      await cache.ensureStreaming();
      expect(seen).toEqual([false]);
      await cache.close();
    });

    it("runs one more reconcile for misses during a reconcile", async () => {
      const { state, opener } = missingOpener();
      const cache = makeEngine(opener);
      const gate = Promise.withResolvers<void>();
      const fetch = vi.fn(async (keys: string[]) => {
        await gate.promise;
        return keys.map((key) => ({ key, name: "fresh" }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set("k", { key: "k", name: "stale" });
      await cache.ensureStreaming();
      state.onMissed?.();
      state.onMissed?.();
      state.onMissed?.();
      expect(cache.epoch).toBe(1);
      gate.resolve();
      await expect.poll(() => fetch.mock.calls.length).toBe(2);
      await sleep.sleep(TimeSpan.milliseconds(20));
      expect(fetch).toHaveBeenCalledTimes(2);
      await cache.close();
    });
  });

  describe("denied change stream", () => {
    /** An opener the cluster refuses until `allow` flips. */
    const deniedOpener = () => {
      const state = { allow: false, opens: 0 };
      const opener = async (): Promise<framer.Streamer> => {
        state.opens += 1;
        if (!state.allow) throw new AccessDeniedError("no permission to stream");
        return new MockStreamer();
      };
      return { state, opener };
    };

    it("rejects ensureStreaming and stays at epoch 0", async () => {
      const { opener } = deniedOpener();
      const cache = makeEngine(opener);
      cache.createTable<string, Doc>({ name: "docs" });
      await expect(cache.ensureStreaming()).rejects.toThrow(AccessDeniedError);
      expect(cache.epoch).toBe(0);
      await cache.close();
    });

    it("refetches subscribed answers until the stream is allowed", async () => {
      const { state, opener } = deniedOpener();
      const cache = makeEngine(opener);
      const { source, fetch, space } = createNamedDocs(cache);
      const detach = space.onChange("k1", vi.fn());
      await space.retrieve("k1");
      await expect.poll(() => state.opens).toBeGreaterThan(0);
      source.name = "second";
      // denied: the subscribed answer has nothing keeping it current
      await expect(space.retrieve("k1")).resolves.toEqual({
        key: "k1",
        name: "second",
      });
      expect(fetch).toHaveBeenCalledTimes(2);
      state.allow = true;
      await cache.ensureStreaming();
      // the epoch bump reconfirms maintained answers: let it land before
      // measuring what the next read costs
      await expect.poll(() => fetch.mock.calls.length).toBeGreaterThan(2);
      const reconfirmed = fetch.mock.calls.length;
      source.name = "third";
      // live again: maintenance is trustworthy, so the read serves the cache
      await expect(space.retrieve("k1")).resolves.toEqual({
        key: "k1",
        name: "second",
      });
      expect(fetch).toHaveBeenCalledTimes(reconfirmed);
      detach();
      await cache.close();
    });

    it("stops maintaining answers when the stream is revoked mid-session", async () => {
      const state = { opens: 0 };
      const opener = async (): Promise<framer.Streamer> => {
        state.opens += 1;
        if (state.opens === 1) return failingStreamer();
        throw new AccessDeniedError("access revoked");
      };
      const cache = makeEngine(opener);
      const { source, space } = createNamedDocs(cache);
      const detach = space.onChange("k1", vi.fn());
      await cache.ensureStreaming();
      await space.retrieve("k1");
      await expect.poll(() => state.opens).toBeGreaterThan(1);
      source.name = "second";
      await expect(space.retrieve("k1")).resolves.toEqual({
        key: "k1",
        name: "second",
      });
      // the dead stream is discarded, so the next demand asks the cluster again
      const opens = state.opens;
      await expect(cache.ensureStreaming()).rejects.toThrow(AccessDeniedError);
      expect(state.opens).toBeGreaterThan(opens);
      detach();
      await cache.close();
    });
  });

  describe("record cap", () => {
    const capped = (openStreamer: framer.StreamOpener) =>
      new query.Cache({
        openStreamer,
        breaker: { baseInterval: TimeSpan.milliseconds(1) },
        onError: vi.fn(),
        onStreamRetry: vi.fn(),
        recordCap: 10,
      });
    const docs = (n: number): Doc[] =>
      Array.from({ length: n }, (_, i) => ({ key: `${i}`, name: `${i}` }));

    it("should drop records past the cap while the stream is live", async () => {
      const cache = capped(async () => new MockStreamer());
      const table = cache.createTable<string, Doc>({ name: "docs" });
      await cache.ensureStreaming();
      table.set(docs(11));
      await sleep.sleep(TimeSpan.milliseconds(1));
      table.set(mustAt(docs(12), 11));
      await expect.poll(() => table.size).toBe(9);
      await cache.close();
    });

    it("should return every record of a fetch that passes the cap", async () => {
      const cache = capped(async () => new MockStreamer());
      const table = cache.createTable<string, Doc>({ name: "docs" });
      const space = cache.queries<string, Doc[], string, Doc>({
        name: "docs",
        table,
        fetch: async () => {
          table.set(docs(12));
          return docs(12).map(({ key }) => key);
        },
        compose: (records) => records,
        matches: () => true,
      });
      await cache.ensureStreaming();
      expect(await space.retrieve("all")).toEqual(docs(12));
      await cache.close();
    });

    it("should compose a record that its source keeps through a trim", async () => {
      const cache = capped(async () => new MockStreamer());
      const source = cache.createTable<string, Doc>({ name: "docs" });
      const derived = cache.derive<string, Doc, Doc>({
        name: "docs.derived",
        source,
        compose: (doc) => doc,
      });
      const single = cache.queries<string, Doc, string, Doc>({
        name: "doc",
        table: derived,
        fetch: async (key) => [mustAt(await source.retrieve([key]), 0).key],
        compose: (records) => mustAt(records, 0),
        keyOf: (key) => key,
        single: true,
      });
      await cache.ensureStreaming();
      source.set(docs(11));
      await sleep.sleep(TimeSpan.milliseconds(1));
      // An unchanged ingest touches each source record, not its derived entry.
      source.ingest(docs(11));
      source.set(mustAt(docs(12), 11));
      await sleep.sleep(TimeSpan.milliseconds(1));
      expect(await single.retrieve("0")).toEqual(docs(1)[0]);
      await cache.close();
    });

    it("should keep records that a maintained answer holds", async () => {
      const cache = capped(async () => new MockStreamer());
      const table = cache.createTable<string, Doc>({ name: "docs" });
      const space = cache.queries<string, Doc[], string, Doc>({
        name: "docs",
        table,
        fetch: async () => {
          table.set(docs(11));
          return docs(11).map(({ key }) => key);
        },
        compose: (records) => records,
        matches: () => true,
      });
      space.onChange("all", vi.fn());
      await space.retrieve("all");
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(table.size).toBe(11);
      await cache.close();
    });

    it("should forget an unmaintained answer whose records dropped", async () => {
      const cache = capped(async () => new MockStreamer());
      const table = cache.createTable<string, Doc>({ name: "docs" });
      const space = cache.queries<string, Doc[], string, Doc>({
        name: "docs",
        table,
        fetch: async () => {
          table.set(docs(3));
          return ["0", "1", "2"];
        },
        compose: (records) => records,
        matches: () => true,
      });
      await cache.ensureStreaming();
      await space.retrieve("some");
      table.set(docs(20).slice(3));
      await sleep.sleep(TimeSpan.milliseconds(1));
      table.set(mustAt(docs(21), 20));
      await expect.poll(() => table.size).toBe(9);
      expect(space.getCached("some")).toBeUndefined();
      await cache.close();
    });

    it("should drop the records written offline once the stream reopens", async () => {
      const first = new MockStreamer();
      const reopen = Promise.withResolvers<void>();
      let opens = 0;
      const cache = capped(async () => {
        opens++;
        if (opens === 1) return first;
        await reopen.promise;
        return new MockStreamer();
      });
      const table = cache.createTable<string, Doc>({ name: "docs" });
      await cache.ensureStreaming();
      first.drop();
      await expect.poll(() => opens).toBe(2);
      table.set(docs(11));
      reopen.resolve();
      await expect.poll(() => cache.epoch).toBe(2);
      table.set(mustAt(docs(12), 11));
      await expect.poll(() => table.size).toBe(9);
      await cache.close();
    });

    it("should drop nothing while the stream is down", async () => {
      const first = new MockStreamer();
      let opens = 0;
      const cache = capped(async () => {
        opens++;
        if (opens === 1) return first;
        throw new Unreachable();
      });
      const table = cache.createTable<string, Doc>({ name: "docs" });
      await cache.ensureStreaming();
      first.drop();
      await expect.poll(() => opens).toBeGreaterThan(1);
      table.set(docs(11));
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(table.size).toBe(11);
      await cache.close();
    });
  });

  describe("stream down", () => {
    it("notifies its listeners when the stream drops", async () => {
      const first = new MockStreamer();
      let opens = 0;
      const cache = makeEngine(async () => {
        opens++;
        return opens === 1 ? first : new MockStreamer();
      });
      const down = vi.fn();
      cache.onStreamDown(down);
      await cache.ensureStreaming();
      expect(down).not.toHaveBeenCalled();
      first.drop();
      await expect.poll(() => down.mock.calls.length).toBe(1);
      await expect.poll(() => cache.epoch).toBe(2);
      await cache.close();
    });

    it("is live only while the stream is open", async () => {
      const first = new MockStreamer();
      let opens = 0;
      const cache = makeEngine(async () => {
        opens++;
        return opens === 1 ? first : new MockStreamer();
      });
      const liveWhenDown: boolean[] = [];
      cache.onStreamDown(() => liveWhenDown.push(cache.live));
      expect(cache.live).toBe(false);
      await cache.ensureStreaming();
      expect(cache.live).toBe(true);
      first.drop();
      await expect.poll(() => liveWhenDown).toEqual([false]);
      await expect.poll(() => cache.epoch).toBe(2);
      expect(cache.live).toBe(true);
      await cache.close();
      expect(cache.live).toBe(false);
    });

    it("notifies its listeners when the cache closes", async () => {
      const cache = makeEngine();
      const down = vi.fn();
      cache.onStreamDown(down);
      await cache.ensureStreaming();
      await cache.close();
      expect(down).toHaveBeenCalledTimes(1);
    });
  });

  describe("dead change stream", () => {
    it("stops maintaining answers once reconnects run out", async () => {
      const cache = makeEngine(async () => failingStreamer(), { maxRetries: 1 });
      const { source, space } = createNamedDocs(cache);
      const detach = space.onChange("k1", vi.fn());
      await cache.ensureStreaming();
      await space.retrieve("k1");
      source.name = "second";
      // the cached answer stands until the stream gives up reconnecting
      await expect
        .poll(async () => (await space.retrieve("k1")).name)
        .toEqual("second");
      detach();
      await cache.close();
    });

    it("bumps the epoch and reconciles when a later demand reopens it", async () => {
      let opens = 0;
      const cache = makeEngine(
        async (): Promise<framer.Streamer> => {
          opens++;
          if (opens === 1) return failingStreamer();
          if (opens === 2) throw new Error("unreachable");
          return new MockStreamer();
        },
        { maxRetries: 1 },
      );
      const fetch = vi.fn(async (keys: string[]) =>
        keys.map((key) => ({ key, name: "b" })),
      );
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      const epochs: number[] = [];
      cache.onEpoch((epoch) => epochs.push(epoch));
      await cache.ensureStreaming();
      table.set("k1", { key: "k1", name: "a" });
      await expect
        .poll(async () => {
          await cache.ensureStreaming();
          return opens;
        })
        .toBe(3);
      expect(epochs).toEqual([1, 2]);
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "b" });
      expect(fetch).toHaveBeenCalledWith(["k1"]);
      await cache.close();
    });
  });

  describe("reconciliation", () => {
    it("leaves tables without a fetch untouched", async () => {
      const cache = makeReopeningEngine();
      const table = cache.createTable<string, Doc>({ name: "docs" });
      table.set("k1", { key: "k1", name: "a" });
      await cache.ensureStreaming();
      await expect.poll(() => cache.epoch).toBe(2);
      expect(table.get("k1")).toEqual({ key: "k1", name: "a" });
      await cache.close();
    });

    it("applies streamed sets to locally deleted keys after a reopen", async () => {
      const schema = z.object({ key: z.string(), name: z.string() });
      const first = new MockStreamer();
      const second = new MockStreamer([
        new framer.Frame({ docs_set: new Series([{ key: "k1", name: "b" }]) }),
      ]);
      let opens = 0;
      const cache = makeEngine(async () => (opens++ === 0 ? first : second));
      const table = cache.createTable<string, Doc>({
        name: "docs",
        fetch: async () => [],
        listen: [
          query.createSetListener("docs_set", schema),
          query.createDeleteListener("docs_delete", z.string()),
        ],
      });
      await cache.ensureStreaming();
      table.set("k1", { key: "k1", name: "a" });
      table.delete("k1");
      first.drop();
      await expect.poll(() => table.get("k1")).toEqual({ key: "k1", name: "b" });
      await cache.close();
    });

    it("skips the fetch when the table is empty", async () => {
      const fetch = vi.fn(async () => []);
      const cache = makeReopeningEngine();
      cache.createTable({ name: "docs", fetch });
      await cache.ensureStreaming();
      await expect.poll(() => cache.epoch).toBe(2);
      expect(fetch).not.toHaveBeenCalled();
      await cache.close();
    });

    it("probes keys individually when a strict fetch rejects the batch", async () => {
      const fetch = vi.fn(async (keys: string[]) => {
        if (keys.includes("gone"))
          throw new NotFoundError("Docs with keys [gone] not found");
        return keys.map((k) => ({ key: k, name: `${k}-fresh` }));
      });
      const cache = makeReopeningEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set([
        { key: "kept", name: "stale" },
        { key: "gone", name: "deleted-on-server" },
      ]);
      await cache.ensureStreaming();
      await expect.poll(() => table.status("gone")).toBe("tombstoned");
      expect(table.get("kept")).toEqual({ key: "kept", name: "kept-fresh" });
      await cache.close();
    });

    it("narrows a rejected batch in halves instead of probing every key", async () => {
      const keys = Array.from({ length: 64 }, (_, i) => `k${i}`);
      const fetch = vi.fn(async (batch: string[]) => {
        if (batch.includes("k17"))
          throw new NotFoundError("Docs with keys [k17] not found");
        return batch.map((k) => ({ key: k, name: `${k}-fresh` }));
      });
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set(keys.map((k) => ({ key: k, name: "stale" })));
      await cache.ensureStreaming();
      await expect.poll(() => table.status("k17")).toBe("tombstoned");
      expect(table.get("k63")).toEqual({ key: "k63", name: "k63-fresh" });
      // One batch, then two halves at each of six levels.
      expect(fetch).toHaveBeenCalledTimes(13);
      await cache.close();
    });

    it("tombstones every key when the whole batch has vanished", async () => {
      const onError = vi.fn();
      let opens = 0;
      const cache = new query.Cache({
        openStreamer: async (): Promise<framer.Streamer> => {
          opens++;
          if (opens === 1) return failingStreamer();
          return new MockStreamer();
        },
        breaker: { baseInterval: TimeSpan.milliseconds(1) },
        onError,
      });
      const fetch = vi.fn(async (keys: string[]): Promise<Doc[]> => {
        throw new NotFoundError(`Docs with keys [${keys.join(",")}] not found`);
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set([
        { key: "a", name: "one" },
        { key: "b", name: "two" },
      ]);
      await cache.ensureStreaming();
      await expect.poll(() => table.status("a")).toBe("tombstoned");
      expect(table.status("b")).toBe("tombstoned");
      expect(onError).not.toHaveBeenCalled();
      await cache.close();
    });

    it("reports the failure when a probe rejects with a non-NotFound error", async () => {
      const onError = vi.fn();
      const cache = new query.Cache({
        openStreamer: async () => new MockStreamer(),
        onError,
      });
      const fetch = vi.fn(async (keys: string[]): Promise<Doc[]> => {
        if (keys.length > 1)
          throw new NotFoundError(`Docs with keys [${keys.join(",")}] not found`);
        if (keys[0] === "b") throw new Error("network");
        return keys.map((k) => ({ key: k, name: `${k}-fresh` }));
      });
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set([
        { key: "a", name: "one" },
        { key: "b", name: "two" },
      ]);
      await cache.ensureStreaming();
      await expect.poll(() => onError.mock.calls.length).toBe(1);
      const error = mustAt(onError.mock.calls, 0)[0] as Error;
      expect(error.message).toBe("Failed to refresh cached data");
      expect(table.get("a")).toEqual({ key: "a", name: "one" });
      expect(table.get("b")).toEqual({ key: "b", name: "two" });
      await cache.close();
    });

    it("stays silent when a fetch fails because the cluster is unreachable", async () => {
      const onError = vi.fn();
      let opens = 0;
      const cache = new query.Cache({
        openStreamer: async (): Promise<framer.Streamer> => {
          opens++;
          if (opens === 1) return failingStreamer();
          return new MockStreamer();
        },
        breaker: { baseInterval: TimeSpan.milliseconds(1) },
        onError,
      });
      const unreachable = cache.createTable<string, Doc>({
        name: "unreachable",
        fetch: async () => {
          throw new Unreachable();
        },
      });
      const disconnected = cache.createTable<string, Doc>({
        name: "disconnected",
        fetch: async () => {
          throw new DisconnectedError();
        },
      });
      const reachable = cache.createTable<string, Doc>({
        name: "reachable",
        fetch: async (keys) => keys.map((k) => ({ key: k, name: "fresh" })),
      });
      unreachable.set("u1", { key: "u1", name: "stale" });
      disconnected.set("d1", { key: "d1", name: "stale" });
      reachable.set("r1", { key: "r1", name: "stale" });
      await cache.ensureStreaming();
      // The reachable table refreshing proves the reconcile pass ran.
      await expect
        .poll(() => reachable.get("r1"))
        .toEqual({ key: "r1", name: "fresh" });
      expect(onError).not.toHaveBeenCalled();
      expect(unreachable.get("u1")).toEqual({ key: "u1", name: "stale" });
      expect(disconnected.get("d1")).toEqual({ key: "d1", name: "stale" });
      await cache.close();
    });

    it("stays silent when a fetch fails because the client logged out", async () => {
      const onError = vi.fn();
      const cache = new query.Cache({
        openStreamer: async () => new MockStreamer(),
        onError,
      });
      const loggedOut = cache.createTable<string, Doc>({
        name: "loggedOut",
        fetch: async () => {
          throw new MissingCredentialsError();
        },
      });
      const reachable = cache.createTable<string, Doc>({
        name: "reachable",
        fetch: async (keys) => keys.map((k) => ({ key: k, name: "fresh" })),
      });
      loggedOut.set("l1", { key: "l1", name: "stale" });
      reachable.set("r1", { key: "r1", name: "stale" });
      await cache.ensureStreaming();
      await expect
        .poll(() => reachable.get("r1"))
        .toEqual({ key: "r1", name: "fresh" });
      expect(onError).not.toHaveBeenCalled();
      expect(loggedOut.get("l1")).toEqual({ key: "l1", name: "stale" });
      await cache.close();
    });

    it("continues reconciling other tables when one fetch fails", async () => {
      const cache = makeReopeningEngine();
      const goodFetch = vi.fn(async (keys: string[]) =>
        keys.map((k) => ({ key: k, name: "fresh" })),
      );
      const bad = cache.createTable<string, Doc>({
        name: "bad",
        fetch: async () => {
          throw new Error("network");
        },
      });
      const good = cache.createTable<string, Doc>({
        name: "good",
        fetch: goodFetch,
      });
      bad.set("b1", { key: "b1", name: "a" });
      good.set("g1", { key: "g1", name: "stale" });
      await cache.ensureStreaming();
      await expect.poll(() => good.get("g1")).toEqual({ key: "g1", name: "fresh" });
      expect(bad.get("b1")).toEqual({ key: "b1", name: "a" });
      await cache.close();
    });

    it("discards a reconcile that completes after a reset", async () => {
      const { promise: gate, resolve: release } = Promise.withResolvers<Doc[]>();
      const fetch = vi.fn(async () => await gate);
      const cache = makeReopeningEngine();
      const table = cache.createTable<string, Doc>({ name: "docs", fetch });
      table.set([{ key: "kept", name: "stale" }]);
      await cache.ensureStreaming();
      await expect.poll(() => fetch.mock.calls.length).toBe(1);
      await cache.reset();
      release([{ key: "kept", name: "old-cluster" }]);
      await gate;
      await sleep.sleep(TimeSpan.milliseconds(5));
      expect(table.get("kept")).toBeUndefined();
      expect(table.keys()).toEqual([]);
      await cache.close();
    });
  });

  describe("reset", () => {
    it("clears every table and returns the epoch to 0", async () => {
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs" });
      table.set("k1", { key: "k1", name: "a" });
      table.set("k2", { key: "k2", name: "b" });
      table.delete("k2");
      await cache.ensureStreaming();
      expect(cache.epoch).toBe(1);
      const epochs: number[] = [];
      cache.onEpoch((epoch) => epochs.push(epoch));
      await cache.reset();
      expect(cache.epoch).toBe(0);
      expect(epochs).toEqual([0]);
      expect(table.get()).toEqual([]);
      expect(table.status("k1")).toEqual("unknown");
      expect(table.status("k2")).toEqual("unknown");
      await cache.close();
    });

    it("should notify that the stream went down", async () => {
      const cache = makeEngine();
      await cache.ensureStreaming();
      const liveWhenDown: boolean[] = [];
      cache.onStreamDown(() => liveWhenDown.push(cache.live));
      await cache.reset();
      expect(liveWhenDown).toEqual([false]);
      await cache.close();
    });

    it("reopens the stream on the next demand and returns to epoch 1", async () => {
      const cache = makeEngine();
      cache.createTable<string, Doc>({ name: "docs" });
      await cache.ensureStreaming();
      expect(cache.epoch).toBe(1);
      await cache.reset();
      await cache.ensureStreaming();
      expect(cache.epoch).toBe(1);
      await cache.close();
    });

    it("resets answer spaces so subscribers refetch", async () => {
      const cache = makeEngine();
      const table = cache.createTable<string, Doc>({ name: "docs" });
      const space = cache.queries<string, Doc, string, Doc>({
        name: "docs",
        table,
        fetch: async (key) => {
          table.set(key, { key, name: "fetched" });
          return [key];
        },
        compose: (records) => mustAt(records, 0),
        keyOf: (query) => query,
        single: true,
      });
      await space.retrieve("k1");
      expect(space.getCached("k1")).toEqual({ key: "k1", name: "fetched" });
      const results: Array<query.Cached<Doc> | undefined> = [];
      const detach = space.onChange("k1", (result) => results.push(result));
      await cache.reset();
      expect(results).toEqual([undefined]);
      expect(space.getCached("k1")).toBeUndefined();
      await expect(space.retrieve("k1")).resolves.toEqual({
        key: "k1",
        name: "fetched",
      });
      detach();
      await cache.close();
    });

    it("ignores open callbacks from a streamer retired mid-open", async () => {
      const { promise: gate, resolve: release } = Promise.withResolvers<void>();
      const cache = makeEngine(async () => {
        await gate;
        return new MockStreamer();
      });
      cache.createTable<string, Doc>({ name: "docs" });
      const epochs: number[] = [];
      cache.onEpoch((epoch) => epochs.push(epoch));
      const demanded = cache.ensureStreaming();
      const resetting = cache.reset();
      release();
      await Promise.all([demanded, resetting]);
      expect(cache.epoch).toBe(0);
      expect(epochs).toEqual([0]);
      await cache.ensureStreaming();
      expect(cache.epoch).toBe(1);
      await cache.close();
    });

    it("drains a late frame from the retired stream before clearing", async () => {
      const schema = z.object({ key: z.string(), name: z.string() });
      const delivered = vi.fn();
      const cache = makeEngine(async () =>
        lateFrameStreamer(
          new framer.Frame({ docs_set: new Series([{ key: "k9", name: "late" }]) }),
        ),
      );
      const table = cache.createTable<string, Doc>({
        name: "docs",
        listen: [query.createSetListener("docs_set", schema)],
      });
      cache.listen({
        channel: "docs_set",
        records: "documents",
        schema,
        onChange: delivered,
      });
      await cache.ensureStreaming();
      await cache.reset();
      await expect.poll(() => delivered.mock.calls.length).toBe(1);
      expect(table.get()).toEqual([]);
      await cache.close();
    });

    it("completes the reset when closing the retired stream fails", async () => {
      const onError = vi.fn();
      const cache = new query.Cache({
        openStreamer: async () => {
          const streamer = new MockStreamer();
          streamer.close = () => {
            throw new Error("socket already dead");
          };
          return streamer;
        },
        onError,
      });
      const table = cache.createTable<string, Doc>({ name: "docs" });
      table.set("k1", { key: "k1", name: "a" });
      await cache.ensureStreaming();
      expect(cache.epoch).toBe(1);
      await cache.reset();
      expect(cache.epoch).toBe(0);
      expect(table.get()).toEqual([]);
      expect(onError).toHaveBeenCalledWith(
        new Error("failed to close retired stream", {
          cause: new Error("socket already dead"),
        }),
      );
    });
  });
});
