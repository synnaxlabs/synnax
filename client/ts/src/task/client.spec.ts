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
  type record,
  Series,
  TimeSpan,
  TimeStamp,
  url,
  uuid,
} from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { query } from "@/query";
import { status } from "@/status";
import { task } from "@/task";
import { PushStreamer, readsChannelSlots, testCoreAddress } from "@/testutil";

// Every request fails, so the cache holds only what the stream delivers.
const unary: UnaryClient = {
  use: () => {},
  send: async (target: string) => {
    throw new Error(`unexpected request to ${target}`);
  },
};

const createStreamedClient = async (recordCap?: number, core = unary) => {
  const stream = new PushStreamer();
  const cache = new query.Cache({
    openStreamer: async () => stream,
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: () => {},
    recordCap,
  });
  onTestFinished(async () => await cache.close());
  const coreURL = new url.URL(testCoreAddress());
  const frames = new framer.Client({
    stream: new WebSocketClient({ endpoint: coreURL, codec: binary.JSON_CODEC }),
    unary,
    file: new HTTPClient({ endpoint: coreURL, codec: binary.JSON_CODEC }),
    retrieveChannels: async () => [],
    retrieveTopLevel: async () => [],
    lookUpProject: async () => "",
  });
  const statuses = new status.Client({ unary: core, cache });
  const tasks = new task.Client({
    unary: core,
    framer: frames,
    cache,
    channels: cache.createTable({ name: "channels" }),
    groups: cache.createTable({ name: "folders" }),
    statuses,
    lookUpChannels: async () => [],
  });
  await cache.ensureStreaming();
  return { stream, tasks, statuses };
};

const STATUS_KEY = "5c1e7a0b-2d3f-4e6a-8b9c-0d1e2f3a4b5c";

const createStatus = (
  key: task.Key,
  message: string,
  time: TimeStamp,
  statusKey: string = STATUS_KEY,
) => ({
  key: statusKey,
  name: "Task status",
  variant: "warning" as const,
  message,
  time,
  labels: [],
  owner: task.resourceID(key),
  details: { running: false, cmd: "", data: {} },
});

const cachedStatusMessage = (tasks: task.Client, key: task.Key) => {
  const cached = tasks.watch(key).getCached();
  return query.isLive(cached) ? cached.status?.message : undefined;
};

// Streams the create of an undeployed task, as another client's create arrives.
const pushRemoteCreate = (stream: PushStreamer, key: task.Key, name: string): void =>
  stream.push(
    new framer.Frame({
      [task.ACTION_CHANNEL_NAME]: new Series([
        {
          key,
          dispatchKey: "remote-dispatch",
          seq: 1,
          actions: [
            task.create({
              task: {
                key,
                name,
                type: "test",
                config: {},
                status: createStatus(key, "Task not deployed", TimeStamp.now()),
              },
            }),
          ],
        },
      ]),
    }),
  );

describe("task.Client", () => {
  describe("a task another client creates", () => {
    it("should hold the status its create carries before the status streams in", async () => {
      const { stream, tasks } = await createStreamedClient();
      const key = "0a7d3c2e-6f1b-4c5d-9e8f-1a2b3c4d5e6f";
      const cachedMessage = () => cachedStatusMessage(tasks, key);
      pushRemoteCreate(stream, key, "created remotely");
      await expect.poll(() => query.isLive(tasks.watch(key).getCached())).toBe(true);
      expect(cachedMessage()).toBe("Task not deployed");
      stream.push(
        new framer.Frame({
          [status.SET_CHANNEL_NAME]: new Series([
            createStatus(key, "Task configured", TimeStamp.now().add(TimeSpan.SECOND)),
          ]),
        }),
      );
      await expect.poll(cachedMessage).toBe("Task configured");
    });
  });

  describe("create", () => {
    it("should keep a status that streams in before the answer", async () => {
      const key = "4e2b9d71-0c3a-4f58-8d6e-7a1b2c3d4e5f";
      const now = TimeStamp.now();
      const answered = {
        key,
        handle: "task",
        name: "Task",
        type: "test",
        config: {},
        configHash: "",
        internal: false,
        tares: [],
        status: createStatus(key, "Task not deployed", now),
      };
      const { stream, tasks, statuses } = await createStreamedClient(undefined, {
        ...unary,
        send: async (_, __, ___, resZ) => {
          stream.push(
            new framer.Frame({
              [status.SET_CHANNEL_NAME]: new Series([
                createStatus(key, "Task configured", now.add(TimeSpan.SECOND)),
              ]),
            }),
          );
          await expect
            .poll(() => statuses.ownedBy(task.resourceID(key))?.message)
            .toBe("Task configured");
          return resZ.parse({ tasks: [answered] });
        },
      });
      await tasks.create({ key, name: "Task", type: "test", config: {} });
      expect(cachedStatusMessage(tasks, key)).toBe("Task configured");
    });
  });

  describe("parse", () => {
    const schemas = {
      type: z.literal("pagerduty_alert"),
      config: z.object({
        routingKey: z.string(),
        severity: z.string().default("high"),
      }),
      statusData: z.any().optional(),
    };
    const KEY = "3f6b2a1c-7d8e-4f90-a1b2-c3d4e5f6a7b8";
    const untyped = (tasks: task.Client, config: record.Unknown): task.Task =>
      tasks.sugar({
        key: KEY,
        handle: "alert",
        name: "alert",
        type: "pagerduty_alert",
        config,
        configHash: "",
        internal: false,
        tares: [],
      });

    it("should fill schema defaults on an untyped task", async () => {
      const { tasks } = await createStreamedClient();
      const parsed = tasks.parse(untyped(tasks, { routingKey: "abc" }), schemas);
      expect(query.isLive(parsed) && parsed.config).toEqual({
        routingKey: "abc",
        severity: "high",
      });
    });

    it("should return the same instance for the same task and schemas", async () => {
      const { tasks } = await createStreamedClient();
      const cached = untyped(tasks, { routingKey: "abc" });
      expect(tasks.parse(cached, schemas)).toBe(tasks.parse(cached, schemas));
    });

    it("should return undefined for a task that fails to parse", async () => {
      const { tasks } = await createStreamedClient();
      expect(tasks.parse(untyped(tasks, { routingKey: 1 }), schemas)).toBeUndefined();
    });

    it("should parse the corpse of a deleted task into one stable wrapper", async () => {
      const { tasks } = await createStreamedClient();
      const deleted = new query.Deleted(
        untyped(tasks, { routingKey: "abc" }),
        TimeStamp.now(),
      );
      const parsed = tasks.parse(deleted, schemas);
      expect(query.Deleted.matches(parsed) && parsed.corpse.config.severity).toBe(
        "high",
      );
      expect(tasks.parse(deleted, schemas)).toBe(parsed);
    });
  });

  describe("channel slots", () => {
    const KEY = "3b0f6f0e-52f1-4b52-9d43-6f0c5f0b7a11";
    const OLD_DEVICE = "7d3f1c52-0a4e-4f0b-8f0e-1f7f5a9c2b10";
    const DEVICE = "c2a4e6f8-1b3d-4c5e-9f7a-0b2d4f6a8c0e";
    const PROJECT = "7c9f5a3e-4b6d-4e8f-a0b1-2c3d4e5f6a7b";

    // A client of its own, so no change from another spec file adds a read.
    const createSlots = async () => {
      let stored: task.Payload = {
        key: KEY,
        handle: "read",
        name: "read",
        type: "test",
        configHash: "1",
        // A stored config holds the key of its task.
        config: { key: KEY, device: OLD_DEVICE },
        tares: [],
        internal: false,
      };
      const send = vi.fn(async (target: string, req: unknown) => {
        if (!readsChannelSlots(target, req)) throw new Error(`unexpected ${target}`);
        const slot = { path: ["config", "channel"], name: "sensor", accepts: [] };
        return { tasks: [{ ...stored, channelSlots: [slot] }] };
      });
      const cache = new query.Cache({
        openStreamer: async () => new PushStreamer(),
        onError: () => {},
      });
      onTestFinished(async () => await cache.close());
      const unary = { use: () => {}, send } as unknown as UnaryClient;
      const channels = cache.createTable<channel.Key, channel.Channel>({
        name: "channels",
      });
      const devices = cache.createTable<string, { identifier: string }>({
        name: "devices",
      });
      const tasks = new task.Client({
        unary,
        framer: {} as framer.Client,
        cache,
        channels,
        groups: cache.createTable({ name: "folders" }),
        statuses: new status.Client({ unary, cache }),
        lookUpChannels: async () => [],
      });
      await cache.ensureStreaming();
      vi.useFakeTimers();
      onTestFinished(() => {
        vi.useRealTimers();
      });
      const setTask = (change: Partial<task.Payload>): void => {
        stored = { ...stored, ...change };
        tasks.store.set(new task.Task(stored));
      };
      setTask({});
      /** Lets each read that is due end, and counts the reads so far. */
      const reads = async (): Promise<number> => {
        await vi.advanceTimersByTimeAsync(TimeSpan.seconds(1).milliseconds);
        return send.mock.calls.length;
      };
      const subscribe = () => tasks.channelSlots.watch(KEY).onChange(() => {});
      await tasks.channelSlots.retrieve(KEY);
      return { channels, devices, setTask, reads, subscribe };
    };

    it("should read once for subscribers that come back, and never for none", async () => {
      const { devices, reads, subscribe } = await createSlots();
      expect(await reads()).toBe(1);
      devices.set(OLD_DEVICE, { identifier: "a" });
      expect(await reads()).toBe(1);
      const stops = [subscribe(), subscribe()];
      expect(await reads()).toBe(2);
      stops.forEach((stop) => stop());
      devices.set(OLD_DEVICE, { identifier: "b" });
      expect(await reads()).toBe(2);
    });

    it("should read for a change to the device that the config names now", async () => {
      const { devices, setTask, reads, subscribe } = await createSlots();
      onTestFinished(subscribe());
      const before = await reads();
      setTask({ configHash: "2", config: { key: KEY, device: DEVICE } });
      expect(await reads()).toBe(before + 1);
      devices.set(OLD_DEVICE, { identifier: "a" });
      expect(await reads()).toBe(before + 1);
      devices.set(DEVICE, { identifier: "b" });
      expect(await reads()).toBe(before + 2);
    });

    it("should read once for a move to another project, not for a new name", async () => {
      const { setTask, reads, subscribe } = await createSlots();
      onTestFinished(subscribe());
      const before = await reads();
      setTask({ name: "renamed" });
      expect(await reads()).toBe(before);
      setTask({ project: PROJECT });
      expect(await reads()).toBe(before + 1);
    });

    it("should read once after a burst of channel changes", async () => {
      const { channels, reads, subscribe } = await createSlots();
      onTestFinished(subscribe());
      const before = await reads();
      for (let key = 1; key <= 10; key++)
        channels.set(key, { key, name: `c${key}` } as channel.Channel);
      expect(await reads()).toBe(before + 1);
    });
  });

  describe("record cap", () => {
    it("should keep the status of a held task when it trims statuses", async () => {
      const { stream, tasks, statuses } = await createStreamedClient(10);
      const key = "3b8e1f4a-7c2d-4e9b-a5f6-2c3d4e5f6a7b";
      onTestFinished(tasks.watch(key).onChange(() => {}));
      const cachedMessage = () => cachedStatusMessage(tasks, key);
      pushRemoteCreate(stream, key, "held");
      await expect.poll(cachedMessage).toBe("Task not deployed");
      const pushStatuses = (n: number) =>
        stream.push(
          new framer.Frame({
            [status.SET_CHANNEL_NAME]: new Series(
              Array.from({ length: n }, () =>
                createStatus(uuid.create(), "Other", TimeStamp.now(), uuid.create()),
              ),
            ),
          }),
        );
      pushStatuses(11);
      await expect.poll(() => statuses.store.size).toBe(12);
      pushStatuses(1);
      await expect.poll(() => statuses.store.size).toBe(9);
      expect(statuses.ownedBy(task.resourceID(key))?.message).toBe("Task not deployed");
    });
  });
});

describe("Task", () => {
  it("should carry every stored field in its payload", () => {
    const payload: task.Payload = {
      key: "0a7d3c2e-6f1b-4c5d-9e8f-1a2b3c4d5e6f",
      handle: "t",
      rack: 1,
      project: "7c9f5a3e-4b6d-4e8f-a0b1-2c3d4e5f6a7b",
      name: "t",
      type: "x",
      config: { a: 1 },
      configHash: "h",
      tares: [{ channel: 7, offset: 0.4, input: "in", time: new TimeStamp(1) }],
      internal: false,
      status: undefined,
    };
    expect(new task.Task(payload).payload).toEqual(payload);
  });

  describe("executeCommandSync", () => {
    it("should close its streamer when the command write fails", async () => {
      const close = vi.fn();
      const frameClient = {
        openStreamer: async () => ({
          read: async () => await new Promise(() => {}),
          close,
        }),
        openWriter: async () => {
          throw new Error("denied");
        },
      } as unknown as framer.Client;
      const tsk = new task.Task(
        {
          key: "1",
          handle: "t",
          rack: 1,
          name: "t",
          type: "x",
          config: {},
          configHash: "",
          tares: [],
          internal: false,
        },
        undefined,
        frameClient,
      );
      await expect(tsk.executeCommandSync({ type: "start" })).rejects.toThrow("denied");
      expect(close).toHaveBeenCalledOnce();
    });
  });
});
