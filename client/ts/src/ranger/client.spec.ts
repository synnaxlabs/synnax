// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient, WebSocketClient } from "@synnaxlabs/freighter";
import { binary, Series, TimeStamp, url, uuid } from "@synnaxlabs/x";
import { describe, expect, it, type Mock, vi } from "vitest";

import { framer } from "@/framer";
import { label } from "@/label";
import { ranger } from "@/ranger";
import { createStreamedCache, expectLive, testCoreAddress } from "@/testutil";

const createStreamedClient = async (send: Mock) => {
  const { cache, push } = createStreamedCache();
  const unary = { send, use: vi.fn() };
  const endpoint = new url.URL(testCoreAddress());
  const ranges = new ranger.Client({
    framer: new framer.Client({
      stream: new WebSocketClient({ endpoint, codec: binary.JSON_CODEC }),
      unary,
      file: new HTTPClient({ endpoint, codec: binary.JSON_CODEC }),
      retrieveChannels: async () => [],
      retrieveTopLevel: async () => [],
      lookUpProject: async () => "",
    }),
    unary,
    labels: new label.Client({ unary, cache }),
    cache,
  });
  await cache.ensureStreaming();
  return { ranges, push };
};

describe("ranger.Client", () => {
  describe("configuration", () => {
    const configuration: ranger.Configuration = {
      time: TimeStamp.seconds(3),
      commits: [
        { hash: "3b4f".repeat(10), path: "global", modified: false },
        { project: uuid.create(), hash: "22a4".repeat(10), path: "projects/stand_3" },
      ],
    };
    const createPayload = (): ranger.Payload =>
      ranger.payloadZ.parse({
        key: uuid.create(),
        name: "Hot fire",
        timeRange: { start: TimeStamp.seconds(1), end: TimeStamp.seconds(5) },
      });

    it("should keep the attached configuration on the cached range", async () => {
      const range = createPayload();
      const project = uuid.create();
      const warnings: ranger.AttachWarning[] = [
        { type: "no_commit", project },
        { type: "commit_missing", hash: "3b4f".repeat(10), reason: "Try again later." },
        { type: "modified", project },
        { type: "not_compared", reason: "Attach the configuration again." },
        { type: "changed_since_deploy", project, tasks: [uuid.create()] },
      ];
      const send = vi
        .fn()
        .mockResolvedValueOnce({ ranges: [range] })
        .mockResolvedValueOnce({ range: { ...range, configuration }, warnings })
        .mockResolvedValue({ ranges: [{ ...range, configuration }] });
      const { ranges } = await createStreamedClient(send);
      const retrieved = await ranges.retrieve(range.key);
      expect(retrieved.configuration).toBeUndefined();
      expect(await retrieved.attachConfiguration()).toEqual(warnings);
      expect((await ranges.retrieve(range.key)).configuration).toEqual(configuration);
      expect(send).toHaveBeenCalledTimes(2);
    });

    it("should keep a small edit that comes right after a large one", async () => {
      const range = createPayload();
      const send = vi.fn().mockResolvedValue({ ranges: [range] });
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve(range.key);
      const large = Array.from({ length: 2000 }, (_, i) =>
        ranger.set({ path: ["name"], value: `Hot fire ${i}` }),
      );
      const color = { type: "named", key: uuid.create() };
      const frame = { key: range.key, dispatchKey: "remote" };
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            { ...frame, seq: 1, actions: large },
          ]),
        }),
      );
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            {
              ...frame,
              seq: 2,
              actions: [ranger.set({ path: ["color"], value: color })],
            },
          ]),
        }),
      );
      const got = await ranges.retrieve(range.key);
      expect(got.name).toBe("Hot fire 1999");
      expect(got.color).toEqual(color);
    });

    it("should read a range again when another client attaches", async () => {
      const range = createPayload();
      const send = vi
        .fn()
        .mockResolvedValueOnce({ ranges: [range] })
        .mockResolvedValue({ ranges: [{ ...range, configuration }] });
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve(range.key);
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            {
              key: range.key,
              dispatchKey: "remote-dispatch",
              seq: 1,
              actions: [ranger.configurationAttached({})],
            },
          ]),
        }),
      );
      await expect
        .poll(async () => (await ranges.retrieve(range.key)).configuration)
        .toEqual(configuration);
    });

    it("should read the configuration of a range that a rewrite brings", async () => {
      const range = createPayload();
      const send = vi.fn().mockResolvedValue({ ranges: [{ ...range, configuration }] });
      const { ranges, push } = await createStreamedClient(send);
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            {
              key: range.key,
              dispatchKey: "",
              seq: 1,
              actions: [ranger.create({ range }), ranger.configurationAttached({})],
            },
          ]),
        }),
      );
      await expect
        .poll(async () => (await ranges.retrieve(range.key)).configuration)
        .toEqual(configuration);
    });

    it("should not read a range that it does not hold", async () => {
      const send = vi.fn();
      const { push } = await createStreamedClient(send);
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            {
              key: uuid.create(),
              dispatchKey: "remote-dispatch",
              seq: 1,
              actions: [ranger.configurationAttached({})],
            },
          ]),
        }),
      );
      expect(send).not.toHaveBeenCalled();
    });

    it("should keep a configuration that another client attaches before the answer", async () => {
      const range = createPayload();
      const theirs = { ...configuration, time: TimeStamp.seconds(4) };
      const send = vi.fn().mockResolvedValue({ ranges: [range], seq: 1 });
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve(range.key);
      const watch = ranges.watch(range.key);
      const cached = () => expectLive(watch.getCached()).configuration;
      send.mockImplementation(async (target: string) => {
        if (target === "/range/retrieve")
          return { ranges: [{ ...range, configuration: theirs }], seq: 2 };
        await push(
          new framer.Frame({
            [ranger.ACTION_CHANNEL_NAME]: new Series([
              {
                key: range.key,
                dispatchKey: "remote",
                seq: 2,
                actions: [ranger.configurationAttached({})],
              },
            ]),
          }),
        );
        await expect.poll(cached).toEqual(theirs);
        return { range: { ...range, configuration }, warnings: [] };
      });
      await ranges.attachConfiguration(range.key);
      await expect.poll(cached).toEqual(theirs);
    });
  });

  describe("metadata", () => {
    it("should keep a pair that another client sets during the first read", async () => {
      const pair: ranger.metadata.Pair = {
        range: uuid.create(),
        key: "operator",
        value: "old",
      };
      const { promise: read, resolve: land } = Promise.withResolvers<unknown>();
      const send = vi.fn().mockReturnValueOnce(read);
      const { ranges, push } = await createStreamedClient(send);
      const retrieved = ranges.metadata.retrieve(pair.range);
      await expect.poll(() => send.mock.calls.length).toBe(1);
      const changed = { ...pair, value: "new" };
      await push(
        new framer.Frame({ [ranger.metadata.SET_CHANNEL_NAME]: new Series([changed]) }),
      );
      land({ pairs: [pair] });
      expect(await retrieved).toEqual([changed]);
    });

    it.each(["create", "set"] as const)(
      "should keep a pair that another client sets before a %s returns",
      async (method) => {
        const range = uuid.create();
        const pair: ranger.metadata.Pair = { range, key: "operator", value: "theirs" };
        const send = vi.fn();
        const { ranges, push } = await createStreamedClient(send);
        send.mockImplementation(async (target: string) => {
          if (target === "/range/retrieve")
            return {
              ranges: [
                ranger.payloadZ.parse({
                  key: range,
                  name: "Hot fire",
                  timeRange: { start: TimeStamp.seconds(1), end: TimeStamp.seconds(5) },
                }),
              ],
            };
          if (target === "/range/metadata/retrieve")
            return { pairs: [{ ...pair, value: "old" }] };
          for (const value of ["ours", "theirs"])
            await push(
              new framer.Frame({
                [ranger.metadata.SET_CHANNEL_NAME]: new Series([{ ...pair, value }]),
              }),
            );
          return {};
        });
        const rng = await ranges.retrieve(range);
        await ranges.metadata.retrieve(range);
        await rng.metadata[method]("operator", "ours");
        expect(ranges.metadata.watch(range).getCached()).toEqual([pair]);
      },
    );

    it.each(["create", "set"] as const)(
      "should replace an older read that lands before a %s returns",
      async (method) => {
        const pair = { range: uuid.create(), key: "operator", value: "ours" };
        const key = ranger.metadata.createPairKey(pair);
        const { cache } = createStreamedCache();
        const pairs = cache.createTable<string, ranger.metadata.Pair>({
          name: "range metadata",
        });
        const send = vi.fn(async () => {
          await pairs.track(async (since) => {
            pairs.ingest(key, { ...pair, value: "old" }, { mode: "set", since });
          });
          return {};
        });
        const unary = { send: send as never, use: vi.fn() };
        const metadata = new ranger.metadata.Client(pair.range, unary, pairs);
        await metadata[method](pair.key, pair.value);
        expect(pairs.get(key)).toEqual(pair);
      },
    );

    it("should keep a pair that another client sets after a delete", async () => {
      const pair = { range: uuid.create(), key: "operator", value: "ours" };
      const key = ranger.metadata.createPairKey(pair);
      const { cache } = createStreamedCache();
      const pairs = cache.createTable<string, ranger.metadata.Pair>({
        name: "range metadata",
      });
      pairs.set(key, pair);
      const theirs = { ...pair, value: "theirs" };
      const send = vi.fn(async () => {
        pairs.mirrorDelete([key]);
        pairs.mirrorSet(key, theirs);
        return {};
      });
      const unary = { send: send as never, use: vi.fn() };
      await new ranger.metadata.Client(pair.range, unary, pairs).delete(pair.key);
      expect(pairs.get(key)).toEqual(theirs);
    });

    it("should read a pair that was deleted and then set again", async () => {
      const pair: ranger.metadata.Pair = {
        range: uuid.create(),
        key: "operator",
        value: "first",
      };
      const again = { ...pair, value: "second" };
      const send = vi
        .fn()
        .mockResolvedValueOnce({ pairs: [pair] })
        .mockResolvedValue({ pairs: [again] });
      const { ranges, push } = await createStreamedClient(send);
      expect(await ranges.metadata.retrieve(pair.range)).toEqual([pair]);
      await push(
        new framer.Frame({
          [ranger.metadata.DELETE_CHANNEL_NAME]: new Series([
            ranger.metadata.createPairKey(pair),
          ]),
        }),
      );
      expect(await ranges.metadata.retrieve(pair.range)).toEqual([again]);
    });
  });
});
