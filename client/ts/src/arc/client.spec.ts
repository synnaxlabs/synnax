// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { HTTPClient, WebSocketClient } from "@synnaxlabs/freighter";
import { binary, Series, url, uuid } from "@synnaxlabs/x";
import { describe, expect, it, type Mock, vi } from "vitest";

import { arc } from "@/arc";
import { batch } from "@/batch";
import { framer } from "@/framer";
import { status } from "@/status";
import { task } from "@/task";
import { createStreamedCache, expectLive, testCoreAddress } from "@/testutil";

const createStreamedClient = async (send: Mock) => {
  const { cache, push } = createStreamedCache();
  const unary = { send, use: vi.fn() };
  const endpoint = new url.URL(testCoreAddress());
  const stream = new WebSocketClient({ endpoint, codec: binary.JSON_CODEC });
  const frames = new framer.Client({
    stream,
    unary,
    file: new HTTPClient({ endpoint, codec: binary.JSON_CODEC }),
    retrieveChannels: async () => [],
    retrieveTopLevel: async () => [],
    lookUpProject: async () => "",
  });
  const statuses = new status.Client({ unary, cache });
  const tasks = new task.Client({
    unary,
    framer: frames,
    cache,
    channels: cache.createTable({ name: "channels" }),
    groups: cache.createTable({ name: "folders" }),
    statuses,
    lookUpChannels: async () => [],
  });
  const arcs = new arc.Client({
    unary,
    stream,
    tasks,
    cache,
    statuses,
    batch: new batch.Client(unary),
  });
  await cache.ensureStreaming();
  return { arcs, tasks, push };
};

/** An Arc whose graph holds one node at the given x position. */
const createGraphArc = (key: arc.Key, x: number): arc.Arc =>
  arc.arcZ.parse({
    key,
    name: "Cooldown",
    type: "automation",
    source: {
      mode: "graph",
      graph: { nodes: [{ key: "node", position: { x, y: 0 } }] },
    },
  });

const nodeX = (a: arc.Arc): number | undefined =>
  a.source.mode === "graph" ? a.source.graph.nodes[0]?.position.x : undefined;

describe("arc.Client", () => {
  describe("retrieve", () => {
    it("should drop an Arc that another client deletes during the first read", async () => {
      const key = uuid.create();
      const { promise: read, resolve: land } = Promise.withResolvers<unknown>();
      const send = vi.fn().mockReturnValueOnce(read);
      const { arcs, push } = await createStreamedClient(send);
      const retrieved = arcs.retrieve({ where: { name: { eq: "Cooldown" } } });
      await expect.poll(() => send.mock.calls.length).toBe(1);
      await push(new framer.Frame({ [arc.DELETE_CHANNEL_NAME]: new Series([key]) }));
      land({ arcs: [createGraphArc(key, 0)], seq: 1 });
      expect(await retrieved).toEqual([]);
    });

    it("should read an Arc again that another client edits during the first read", async () => {
      const key = uuid.create();
      const { promise: read, resolve: land } = Promise.withResolvers<unknown>();
      const send = vi
        .fn()
        .mockReturnValueOnce(read)
        .mockResolvedValue({ arcs: [createGraphArc(key, 5)], seq: 2 });
      const { arcs, push } = await createStreamedClient(send);
      const retrieved = arcs.retrieve(key);
      await expect.poll(() => send.mock.calls.length).toBe(1);
      const edit = arc.setNodePosition({ key: "node", position: { x: 5, y: 0 } });
      await push(
        new framer.Frame({
          [arc.SET_CHANNEL_NAME]: new Series([
            { key, dispatchKey: "remote", seq: 2, actions: [edit] },
          ]),
        }),
      );
      land({ arcs: [createGraphArc(key, 0)], seq: 1 });
      await retrieved;
      await expect.poll(() => nodeX(expectLive(arcs.watch(key).getCached()))).toBe(5);
    });
  });

  describe("updateTask", () => {
    const TASK_KEY = "4e2b9d71-0c3a-4f58-8d6e-7a1b2c3d4e5f";

    it("should keep a rename of the task that comes before the answer", async () => {
      const payload = {
        key: TASK_KEY,
        handle: "",
        name: "Cooldown",
        type: "arc",
        config: {},
        configHash: "",
        internal: false,
        tares: [],
      };
      const send = vi.fn().mockResolvedValue({ tasks: [payload], seq: 1 });
      const { arcs, tasks, push } = await createStreamedClient(send);
      await tasks.retrieve(TASK_KEY);
      send.mockImplementation(async () => {
        await push(
          new framer.Frame({
            [task.ACTION_CHANNEL_NAME]: new Series([
              {
                key: TASK_KEY,
                dispatchKey: "remote",
                seq: 2,
                actions: [task.set({ path: ["name"], value: "Renamed" })],
              },
            ]),
          }),
        );
        return { task: payload };
      });
      await arcs.updateTask(uuid.create(), { rack: 1 });
      expect(expectLive(tasks.watch(TASK_KEY).getCached()).name).toBe("Renamed");
    });
  });

  describe("undo", () => {
    it("should send one move for a node that moved three times", async () => {
      const key = uuid.create();
      const send = vi
        .fn()
        .mockResolvedValueOnce({ arcs: [createGraphArc(key, 0)], seq: 1 })
        .mockResolvedValue({ actions: [] });
      const { arcs } = await createStreamedClient(send);
      await arcs.retrieve(key);
      const moveTo = (x: number) =>
        arc.setNodePosition({ key: "node", position: { x, y: 0 } });
      for (const x of [1, 2, 3]) await arcs.dispatch(key, moveTo(x));
      expect(await arcs.undo(key)).toBe(true);
      expect(send.mock.lastCall?.[1].actions).toEqual([moveTo(0)]);
      expect(nodeX(expectLive(arcs.watch(key).getCached()))).toBe(0);
    });
  });
});
