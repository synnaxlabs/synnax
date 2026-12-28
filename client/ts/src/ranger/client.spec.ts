// Copyright 2026 Synnax Labs, Inc.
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
import { createStreamedCache, testCoreAddress } from "@/testutil";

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
        .mockResolvedValueOnce({ range: { ...range, configuration }, warnings });
      const { ranges } = await createStreamedClient(send);
      const retrieved = await ranges.retrieve(range.key);
      expect(retrieved.configuration).toBeUndefined();
      expect(await retrieved.attachConfiguration()).toEqual(warnings);
      expect((await ranges.retrieve(range.key)).configuration).toEqual(configuration);
      expect(send).toHaveBeenCalledTimes(2);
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
  });

  describe("kv", () => {
    it("should keep a pair that another client sets during the first read", async () => {
      const pair: ranger.kv.Pair = {
        range: uuid.create(),
        key: "operator",
        value: "old",
      };
      const { promise: read, resolve: land } = Promise.withResolvers<unknown>();
      const send = vi.fn().mockReturnValueOnce(read);
      const { ranges, push } = await createStreamedClient(send);
      const retrieved = ranges.kv.retrieve(pair.range);
      await expect.poll(() => send.mock.calls.length).toBe(1);
      const changed = { ...pair, value: "new" };
      await push(
        new framer.Frame({ [ranger.kv.SET_CHANNEL_NAME]: new Series([changed]) }),
      );
      land({ pairs: [pair] });
      expect(await retrieved).toEqual([changed]);
    });

    it("should read a pair that was deleted and then set again", async () => {
      const pair: ranger.kv.Pair = {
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
      expect(await ranges.kv.retrieve(pair.range)).toEqual([pair]);
      await push(
        new framer.Frame({
          [ranger.kv.DELETE_CHANNEL_NAME]: new Series([ranger.kv.createPairKey(pair)]),
        }),
      );
      expect(await ranges.kv.retrieve(pair.range)).toEqual([again]);
    });
  });
});
