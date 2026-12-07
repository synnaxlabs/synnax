// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Unreachable } from "@synnaxlabs/freighter";
import { Series } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { z } from "zod";

import { framer } from "@/framer";
import {
  AccessDeniedError,
  ExpiredTokenError,
  InternalError,
  InvalidCredentialsError,
  InvalidTokenError,
  MissingCredentialsError,
  SessionEndedError,
} from "@/index";
import { query } from "@/query";
import { PushStreamer } from "@/testutil";

interface Rec {
  key: string;
  uses?: unknown[];
}

type Request = { keys: string[]; includeUses?: boolean };

describe("Uses", () => {
  it("should give fetched uses the fetch origin", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const createTable = vi.spyOn(cache, "createTable");
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve: async () => [{ key: "a", uses: [] }],
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    const i = createTable.mock.calls.findIndex(([p]) => p.name === "recs.uses");
    const store = createTable.mock.results[i].value;
    const listener = vi.fn();
    store.subscribe(listener);
    await uses.fetch({ keys: ["a"], includeUses: true });
    expect(listener).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ variant: "set", key: "a", origin: "fetch" }),
    );
    await cache.close();
  });

  it("should return the records that strip returns and hold their uses", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const stripped: Rec = { key: "a" };
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve: async () => [{ key: "a", uses: ["b"] }],
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
      strip: () => stripped,
    });
    const {
      records: [record],
    } = await uses.fetch({ keys: ["a"], includeUses: true });
    expect(record).toBe(stripped);
    expect(uses.usesOf("a")).toEqual(["b"]);
    expect(uses.usesOf("b")).toBeUndefined();
    await cache.close();
  });

  it("should hold the seq that a single fetch with uses answers", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const table = cache.createTable<string, Rec>({ name: "recs" });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table,
      key: z.string(),
      retrieve: async () => ({ records: [{ key: "a", uses: [] }], seq: 7 }),
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    await uses.single.space.retrieve({ key: "a", includeUses: true });
    expect(table.seqOf("a")).toBe(7);
    await cache.close();
  });

  it.each([
    ["with uses", true],
    ["without uses", false],
  ])("should answer the seq of the read for a fetch %s", async (_, includeUses) => {
    const cache = new query.Cache({ openStreamer: null });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve: async () => ({ records: [{ key: "a", uses: [] }], seq: 7 }),
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    const { seq } = await uses.fetch({ keys: ["a"], includeUses });
    expect(seq).toBe(7);
    await cache.close();
  });

  it("should hold no uses for a record that the table already holds", async () => {
    const cache = new query.Cache({ openStreamer: null });
    const table = cache.createTable<string, Rec>({ name: "recs" });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table,
      key: z.string(),
      retrieve: async () => [],
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    table.set([{ key: "a" }]);
    uses.created(["a", "b"]);
    const q = { keys: ["a", "b"], includeUses: true };
    expect(uses.match({ key: "a" }, q, true)).toBeNull();
    expect(uses.match({ key: "b" }, q, true)).toBe(true);
    await cache.close();
  });

  it.each([
    ["a record that fails the filter", { includeUses: true }, false, false],
    ["a record whose uses a query does not ask for", {}, true, true],
    ["a record whose uses the client does not hold", { includeUses: true }, true, null],
  ])("should answer the match of %s", async (_, q, matched, expected) => {
    const cache = new query.Cache({ openStreamer: null });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve: async () => [],
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    expect(uses.match({ key: "a" }, { keys: ["a"], ...q }, matched)).toBe(expected);
    await cache.close();
  });

  it.each([
    ["cannot reach the Core", () => new Unreachable()],
    ["runs after a logout", () => new MissingCredentialsError()],
    ["runs with an invalid token", () => new InvalidTokenError()],
    ["runs with an expired token", () => new ExpiredTokenError()],
    ["runs after its session ended", () => new SessionEndedError()],
    ["runs with rejected credentials", () => new InvalidCredentialsError()],
  ])("should not report a refetch that %s", async (_, offline) => {
    const onError = vi.fn();
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream, onError });
    const retrieve = vi
      .fn<(request: Request) => Promise<Rec[]>>()
      .mockRejectedValueOnce(offline())
      .mockRejectedValueOnce(new Error("boom"));
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve,
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await expect.poll(() => retrieve.mock.calls.length).toBe(1);
    // The second refetch fails in a way that reports, so the first has settled.
    stream.push(
      new framer.Frame({
        [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series(["recs:a"]),
      }),
    );
    await expect.poll(() => onError.mock.calls.length).toBe(1);
    const [err] = onError.mock.calls[0];
    expect(InternalError.matches(err)).toBe(true);
    expect(err).toEqual(
      expect.objectContaining({
        message: "Failed to refresh cached data",
        cause: expect.objectContaining({
          message: "failed to refetch recs uses",
          cause: expect.objectContaining({ message: "boom" }),
        }),
      }),
    );
    await cache.close();
  });

  it("should refetch the other uses and drop the uses of a record the caller cannot retrieve", async () => {
    const onError = vi.fn();
    const cache = new query.Cache({
      openStreamer: async () => new PushStreamer(),
      onError,
    });
    const createTable = vi.spyOn(cache, "createTable");
    const retrieve = vi.fn(async ({ keys }: Request): Promise<Rec[]> => {
      if (keys.includes("b")) throw new AccessDeniedError("denied");
      return keys.map((key) => ({ key, uses: [key] }));
    });
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve,
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    const i = createTable.mock.calls.findIndex(([p]) => p.name === "recs.uses");
    const store = createTable.mock.results[i].value;
    uses.created(["a", "b"]);
    uses.trigger.attach(
      { keys: ["a", "b"], includeUses: true },
      () => {},
      () => ["a", "b"],
    );
    await cache.ensureStreaming();
    await expect.poll(() => store.get("a")).toEqual({ key: "a", uses: ["a"] });
    expect(store.status("b")).toBe("unknown");
    expect(onError).not.toHaveBeenCalled();
    await cache.close();
  });

  it("should refetch the uses of a watched record during a stream of changes", async () => {
    // The stream polls on a timer, so it reads frames only as fake time passes.
    vi.useFakeTimers();
    onTestFinished(() => {
      vi.useRealTimers();
    });
    const stream = new PushStreamer();
    const cache = new query.Cache({ openStreamer: async () => stream });
    let usesOfA: string[] = [];
    const retrieve = vi.fn(async ({ keys }: Request): Promise<Rec[]> =>
      keys.map((key) => ({ key, uses: key === "a" ? usesOfA : [] })),
    );
    const uses = new query.Uses<string, Rec, Request>({
      name: "recs",
      cache,
      table: cache.createTable<string, Rec>({ name: "recs" }),
      key: z.string(),
      retrieve,
      request: (key) => ({ keys: "in" in key ? key.in : [key.eq], includeUses: true }),
      type: "recs",
    });
    uses.created(["a"]);
    uses.trigger.attach(
      { keys: ["a"], includeUses: true },
      () => {},
      () => ["a"],
    );
    await cache.ensureStreaming();
    await vi.advanceTimersByTimeAsync(100);
    expect(retrieve).toHaveBeenCalledTimes(1);
    const change = async (key: string): Promise<void> => {
      stream.push(
        new framer.Frame({
          [query.REFERENCE_CHANGE_CHANNEL_NAME]: new Series([`recs:${key}`]),
        }),
      );
      await vi.advanceTimersByTimeAsync(20);
    };
    usesOfA = ["x"];
    await change("a");
    for (let i = 0; i < 20; i++) await change("b");
    expect(uses.usesOf("a")).toEqual(["x"]);
    usesOfA = ["x", "y"];
    await change("a");
    await vi.advanceTimersByTimeAsync(100);
    expect(uses.usesOf("a")).toEqual(["x", "y"]);
    const closed = cache.close();
    await vi.advanceTimersByTimeAsync(5);
    await closed;
  });
});
