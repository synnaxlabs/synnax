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
    const createPayload = (
      overrides: Pick<ranger.Payload, "name"> & Partial<ranger.Payload>,
    ): ranger.Payload =>
      ranger.payloadZ.parse({
        key: uuid.create(),
        timeRange: { start: 0, end: 1 },
        ...overrides,
      });

    // Deletes a range while the client holds a parent, then fails the read it causes.
    const failParentRead = async (exc: Error): Promise<Mock> => {
      const onError = vi.spyOn(console, "error").mockReturnValue(undefined);
      onTestFinished(() => onError.mockRestore());
      const parent = createPayload({ name: "Parent", hasChildren: true });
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
      await new Promise((resolve) => setTimeout(resolve));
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

    it("should keep the mark of a parent that gets a child during the read", async () => {
      const [parent, emptied] = ["Parent", "Emptied"].map((name) =>
        createPayload({ name, hasChildren: true }),
      );
      const { promise: read, resolve } = Promise.withResolvers<unknown>();
      const send = vi
        .fn()
        .mockResolvedValueOnce({ ranges: [parent, emptied] })
        .mockReturnValueOnce(read);
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve([parent.key, emptied.key]);
      await push(
        new framer.Frame({ [ranger.DELETE_CHANNEL_NAME]: new Series([uuid.create()]) }),
      );
      expect(send).toHaveBeenCalledTimes(2);
      const child = createPayload({ name: "Child", parent: parent.key });
      await push(
        new framer.Frame({
          [ranger.ACTION_CHANNEL_NAME]: new Series([
            {
              key: child.key,
              dispatchKey: "remote-dispatch",
              seq: 1,
              actions: [ranger.create({ range: child })],
            },
          ]),
        }),
      );
      resolve({
        ranges: [parent, emptied].map((range) => ({ ...range, hasChildren: false })),
      });
      // The other parent loses its mark once the client applies the read.
      await expect
        .poll(async () => (await ranges.retrieve(emptied.key)).hasChildren)
        .toBe(false);
      expect((await ranges.retrieve(parent.key)).hasChildren).toBe(true);
      expect(send).toHaveBeenCalledTimes(2);
    });

    // Moves two children out of a parent, and holds the reply of the read that the
    // first move causes until after the second move.
    const moveTwoDuringRead = async () => {
      const parent = createPayload({ name: "Parent", hasChildren: true });
      const { promise, resolve, reject } = Promise.withResolvers<unknown>();
      const send = vi
        .fn()
        .mockResolvedValueOnce({ ranges: [parent] })
        .mockReturnValueOnce(promise)
        .mockResolvedValue({ ranges: [{ ...parent, hasChildren: false }] });
      const { ranges, push } = await createStreamedClient(send);
      await ranges.retrieve(parent.key);
      const move = async () =>
        await push(
          new framer.Frame({
            [ranger.ACTION_CHANNEL_NAME]: new Series([
              {
                key: uuid.create(),
                dispatchKey: uuid.create(),
                seq: 1,
                actions: [ranger.remove({ path: [], key: "parent" })],
              },
            ]),
          }),
        );
      await move();
      await move();
      const hasChildren = async () => (await ranges.retrieve(parent.key)).hasChildren;
      return { parent, send, hasChildren, resolve, reject };
    };

    it("should clear the mark when a second move comes during the read", async () => {
      const { parent, send, hasChildren, resolve } = await moveTwoDuringRead();
      resolve({ ranges: [parent] });
      // The client applies the reply in the microtasks that follow it.
      await new Promise((resolve) => setTimeout(resolve));
      await expect.poll(hasChildren).toBe(false);
      expect(send).toHaveBeenCalledTimes(3);
    });

    it("should read again after a failed read when a move came during it", async () => {
      const { send, hasChildren, reject } = await moveTwoDuringRead();
      expect(send).toHaveBeenCalledTimes(2);
      reject(new MissingCredentialsError("logged out"));
      await expect.poll(hasChildren).toBe(false);
      expect(send).toHaveBeenCalledTimes(3);
    });
  });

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
