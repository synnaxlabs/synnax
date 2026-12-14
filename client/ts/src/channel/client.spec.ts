// Copyright 2026 Synnax Labs, Inc.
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
  TimeStamp,
  url,
} from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";
import * as z from "zod";

import { batch } from "@/batch";
import { channel } from "@/channel";
import { framer } from "@/framer";
import { group } from "@/group";
import { ValidationError } from "@/index";
import { query } from "@/query";
import { status } from "@/status";
import { PushStreamer, testCoreAddress } from "@/testutil";

const RENAMED: channel.Payload = {
  key: 1,
  name: "renamed",
  leaseholder: 1,
  dataType: DataType.FLOAT32,
  isIndex: false,
  index: 0,
  virtual: true,
  builtin: false,
  expression: "",
  operations: [],
  calculated: false,
  concurrency: control.Concurrency.exclusive,
  description: "",
};
const OTHER: channel.Payload = { ...RENAMED, key: 2, name: "other" };
const SENTINEL: channel.Payload = { ...RENAMED, key: 3, name: "sentinel" };

const G1 = "5c2b3a4e-0f7d-4f5e-9a51-1d2a3b4c5d6e";
const G2 = "7e1f2a3b-4c5d-4e6f-8a9b-0c1d2e3f4a5b";
const CREATED_KEY = channel.keyZ.parse((3 << 20) | 7);
const CREATED: channel.Stored = {
  name: "created",
  leaseholder: 3,
  dataType: "float32",
  isIndex: false,
  localKey: 7,
  localIndex: 5,
  virtual: false,
  concurrency: control.Concurrency.exclusive,
  operations: undefined,
  expression: "",
  group: undefined,
  description: "",
};

/** Returns a frame of another client's create of the channel. */
const createdFrame = (seq: number) =>
  new framer.Frame({
    [channel.ACTION_CHANNEL_NAME]: new Series([
      {
        key: CREATED_KEY,
        dispatchKey: `create-${seq}`,
        seq,
        actions: [{ type: "create", create: { channel: CREATED } }],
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
}

const createStreamedClient = async ({
  added = [],
  answered,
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
        const { includeUses, where } = channel.retrieveRequestZ.parse(req);
        const keys = where?.key?.in;
        if (includeUses === true && keys != null) {
          usesRetrieves.push(keys);
          const used = [RENAMED, OTHER, SENTINEL].filter((p) => keys.includes(p.key));
          return resSchema.parse({ channels: used.map((p) => ({ ...p, uses: [] })) });
        }
        return resSchema.parse({ channels: [RENAMED, OTHER, SENTINEL] });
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
  const batches = new batch.Client(unary);
  const cache = new query.Cache({
    openStreamer: async () => stream,
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: () => {},
  });
  onTestFinished(async () => await cache.close());
  const coreURL = new url.URL(testCoreAddress());
  const frames = new framer.Client({
    stream: new WebSocketClient({ endpoint: coreURL, codec: binary.JSON_CODEC }),
    unary,
    file: new HTTPClient({ endpoint: coreURL, codec: binary.JSON_CODEC }),
    retrieveChannels: async () => [],
  });
  const moveNothing = (): batch.Request[] => {
    throw new Error("no spec here moves a member into a group");
  };
  const channels = new channel.Client({
    framer: frames,
    unary,
    writer: new channel.Writer(unary),
    statuses: new status.Client({ unary, cache }),
    cache,
    batch: batches,
    groups: new group.Client({
      unary,
      cache,
      batch: batches,
      setGroup: record.map(group.MEMBER_RULES, () => moveNothing),
    }),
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
  return { stream, channels, batches, dispatchKeys, usesRetrieves, pushLateEcho };
};

describe("channel.Client", () => {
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
      await channels.dispatch(
        RENAMED.key,
        channel.set({ path: ["expression"], value: "return 1" }),
      );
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

  describe("the calculated flag", () => {
    const RENAMED_STORED: channel.Stored = {
      ...CREATED,
      name: RENAMED.name,
      leaseholder: 0,
      localKey: RENAMED.key,
      localIndex: 0,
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

    it("should not mark a channel calculated by its expression", async () => {
      const client = await createStreamedClient();
      await pushActions(client, RENAMED.key, setOf("expression", "return 1"));
      const edited = client.channels.store.get(RENAMED.key);
      expect(edited?.expression).toEqual("return 1");
      expect(edited != null && channel.isCalculated(edited)).toBe(false);
      await pushActions(client, CREATED_KEY, {
        type: "create",
        create: { channel: { ...CREATED, virtual: true, expression: "return 1" } },
      });
      const created = client.channels.store.get(CREATED_KEY);
      expect(created != null && channel.isCalculated(created)).toBe(false);
    });

    it("should mark and unmark a channel only when the Core sets calculated", async () => {
      const client = await createStreamedClient();
      const calculated = () => {
        const ch = client.channels.store.get(RENAMED.key);
        return ch != null && channel.isCalculated(ch);
      };
      await pushActions(
        client,
        RENAMED.key,
        setOf("calculated", true),
        setOf("expression", "return 1"),
      );
      expect(calculated()).toBe(true);
      await pushActions(client, RENAMED.key, setOf("expression", ""));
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
        setOf("expression", "return 1"),
        setOf("calculation", calculation),
      );
      await pushActions(
        client,
        RENAMED.key,
        setOf("group", G1),
        setOf("data_type", "float64"),
        setOf("operations", [
          { type: "max", reset_channel: 0, duration: "1000000000" },
        ]),
        { type: "create", create: { channel: RENAMED_STORED } },
      );
      const next = client.channels.store.get(RENAMED.key);
      expect(next?.expression).toEqual("return 1");
      expect(next?.payload.calculation).toEqual(calculation);
      expect(next != null && channel.isCalculated(next)).toBe(true);
    });

    it("should show the status of a calculation until a removal clears its key", async () => {
      const client = await createStreamedClient();
      const calculation = "9d3e4f5a-6b7c-4d8e-9f0a-1b2c3d4e5f60";
      client.stream.push(
        new framer.Frame({
          [status.SET_CHANNEL_NAME]: new Series([
            {
              key: "calculation-status",
              name: RENAMED.name,
              variant: "error",
              message: "Failed to compile calculation",
              time: TimeStamp.now(),
              labels: [],
              owner: { type: "calculation", key: calculation },
              details: {},
            },
          ]),
        }),
      );
      await pushActions(
        client,
        RENAMED.key,
        setOf("calculated", true),
        setOf("calculation", calculation),
      );
      const messageOf = async () =>
        (await client.channels.retrieve(RENAMED.key)).status?.message;
      expect(await messageOf()).toEqual("Failed to compile calculation");
      await pushActions(
        client,
        RENAMED.key,
        setOf("calculated", false),
        setOf("calculation", null),
      );
      expect(
        client.channels.store.get(RENAMED.key)?.payload.calculation,
      ).toBeUndefined();
      expect(await messageOf()).toBeUndefined();
    });
  });

  describe("a channel another client creates", () => {
    it("should cache the channel with the keys its stored form encodes", async () => {
      const { stream, channels } = await createStreamedClient();
      stream.push(createdFrame(1));
      await expect.poll(() => channels.store.get(CREATED_KEY)?.name).toEqual("created");
      expect(channels.store.get(CREATED_KEY)?.index).toEqual((3 << 20) | 5);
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

    it("should keep the cached channel when its create echoes again during a refused dispatch", async () => {
      const answered = Promise.withResolvers<void>();
      const { stream, channels } = await createStreamedClient({
        answered: answered.promise,
      });
      stream.push(createdFrame(1));
      await expect.poll(() => channels.store.has(CREATED_KEY)).toBe(true);
      const before = channels.store.get(CREATED_KEY);
      const sent = channels.dispatch(
        CREATED_KEY,
        channel.set({ path: ["expression"], value: "return 1" }),
      );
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
