// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient, WebSocketClient } from "@synnaxlabs/freighter";
import { binary, Series, url, uuid } from "@synnaxlabs/x";
import { describe, expect, it, type Mock, onTestFinished, vi } from "vitest";

import { framer } from "@/framer";
import { InternalError, MissingCredentialsError } from "@/index";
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
  describe("parent read", () => {
    // Deletes a range while the client holds a parent, then fails the read it causes.
    const failParentRead = async (exc: Error): Promise<Mock> => {
      const onError = vi.spyOn(console, "error").mockReturnValue(undefined);
      onTestFinished(() => onError.mockRestore());
      const parent = ranger.payloadZ.parse({
        key: uuid.create(),
        name: "Parent",
        timeRange: { start: 0, end: 1 },
        hasChildren: true,
      });
      const { promise: read, reject } = Promise.withResolvers<unknown>();
      const send = vi
        .fn()
        .mockResolvedValueOnce({ ranges: [parent] })
        .mockReturnValueOnce(read);
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve(parent.key);
      await push(
        new framer.Frame({ [ranger.DELETE_CHANNEL_NAME]: new Series([uuid.create()]) }),
      );
      expect(send).toHaveBeenCalledTimes(2);
      reject(exc);
      await expect(read).rejects.toBe(exc);
      // The client handles the failure in the microtasks that follow it.
      await new Promise((resolve) => setImmediate(resolve));
      return onError;
    };

    it("should stay silent when the session ends during the read", async () => {
      const onError = await failParentRead(new MissingCredentialsError("logged out"));
      expect(onError).not.toHaveBeenCalled();
    });

    it("should report any other failure of the read", async () => {
      const onError = await failParentRead(new Error("bad reply"));
      expect(onError).toHaveBeenCalledTimes(1);
      const [reported] = onError.mock.calls[0];
      expect(InternalError.matches(reported)).toBe(true);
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
