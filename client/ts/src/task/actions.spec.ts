// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { actions } from "@/actions";
import { mqtt } from "@/mqtt";
import { query } from "@/query";
import { task } from "@/task";

const KEY = "5a7d3e1c-2f4b-4c6d-8e9f-0a1b2c3d4e5f";

const createTask = (): task.Payload =>
  task.payloadZ().parse({
    key: KEY,
    name: "Read",
    type: "ni_analog_read",
    rack: 1,
    configHash: "h1",
    config: {
      sampleRate: 10,
      channels: [
        { key: "a", port: 0, minVal: 0 },
        { key: "b", port: 1, minVal: 0 },
      ],
    },
  });

const channelKeys = (t: task.Payload): string[] =>
  (t.config.channels as Array<{ key: string }>).map(({ key }) => key);

describe("task.reduceAll", () => {
  describe("set", () => {
    it("should set a field at a snake_case path in the camelCase config", () => {
      const { next } = task.reduceAll(createTask(), [
        task.set({ path: ["config", "sample_rate"], value: 20 }),
      ]);
      expect(next.config.sampleRate).toBe(20);
    });

    it("should convert the keys of the value to camelCase", () => {
      const { next } = task.reduceAll(createTask(), [
        task.set({
          path: ["config", "channels", "a"],
          value: { key: "a", port: 3, min_val: 5 },
        }),
      ]);
      expect(next.config.channels).toEqual([
        { key: "a", port: 3, minVal: 5 },
        { key: "b", port: 1, minVal: 0 },
      ]);
    });

    it("should clear a config field that a typed config reads as absent", () => {
      const device = "6b8e4f2d-3a5c-4d7e-9fa0-1b2c3d4e5f60";
      const prev = task.payloadZ().parse({
        ...createTask(),
        type: "mqtt_read",
        config: mqtt.readConfigZ.parse({ device }),
      });
      const { next } = task.reduceAll(prev, [
        task.set({ path: ["config", "device"], value: null }),
      ]);
      expect(mqtt.readConfigZ.parse(next.config).device).toBeUndefined();
    });

    it("should set the name", () => {
      const { next } = task.reduceAll(createTask(), [
        task.set({ path: ["name"], value: "Renamed" }),
      ]);
      expect(next.name).toBe("Renamed");
    });

    it("should set the tares that the Core stored", () => {
      const { next } = task.reduceAll(createTask(), [
        task.set({
          path: ["tares"],
          value: [
            { channel: 7, offset: 0.4, input: "in", time: "1766926800000000000" },
          ],
        }),
      ]);
      expect(next.tares).toEqual([
        {
          channel: 7,
          offset: 0.4,
          input: "in",
          time: new TimeStamp(1766926800000000000n),
        },
      ]);
    });

    it("should move the task into a project and back", () => {
      const project = "7c9f5a3e-4b6d-4e8f-a0b1-2c3d4e5f6a7b";
      const moved = task.reduceAll(createTask(), [
        task.set({ path: ["project"], value: project }),
      ]);
      expect(moved.next.project).toBe(project);
      const back = task.reduceAll(moved.next, [
        task.remove({ path: [], key: "project" }),
      ]);
      expect(back.next.project).toBeUndefined();
    });

    it("should set the config hash that the Core broadcasts", () => {
      const { next } = task.reduceAll(createTask(), [
        task.set({ path: ["config_hash"], value: "h2" }),
      ]);
      expect(next.configHash).toBe("h2");
    });

    it("should return a snake_case inverse that restores the task", () => {
      const prev = createTask();
      const { next, inverse } = task.reduceAll(prev, [
        task.set({ path: ["config", "channels", "a"], value: { key: "a", port: 3 } }),
      ]);
      expect(inverse).toEqual([
        task.set({
          path: ["config", "channels", "a"],
          value: { key: "a", port: 0, min_val: 0 },
        }),
      ]);
      expect(task.reduceAll(next, inverse).next).toEqual(prev);
    });

    it("should target the path of the set", () => {
      const { targets } = task.reduceAll(createTask(), [
        task.set({ path: ["config", "sample_rate"], value: 20 }),
      ]);
      expect(targets).toEqual(["config.sample_rate"]);
    });

    it("should do nothing when a guard does not hold", () => {
      const prev = createTask();
      const res = task.reduceAll(prev, [
        task.set({
          path: ["config", "sample_rate"],
          value: 20,
          guards: [{ path: ["type"], value: "ni_digital_read" }],
        }),
      ]);
      expect(res).toEqual({ next: prev, inverse: [], targets: [], touches: [] });
      expect(res.next).toBe(prev);
    });

    it("should throw when the task cannot hold the value", () => {
      expect(() =>
        task.reduceAll(createTask(), [
          task.set({ path: ["config", "sample_rate", "hz"], value: 20 }),
        ]),
      ).toThrow("[config, sampleRate]: the value is not an object or a list");
    });
  });

  describe("insert", () => {
    it("should insert a camelCase entry after the given entry", () => {
      const { next, targets } = task.reduceAll(createTask(), [
        task.insert({
          path: ["config", "channels"],
          value: { key: "c", port: 2, min_val: 1 },
          after: "a",
        }),
      ]);
      expect(channelKeys(next)).toEqual(["a", "c", "b"]);
      expect(next.config.channels).toContainEqual({ key: "c", port: 2, minVal: 1 });
      expect(targets).toEqual(["config.channels.c"]);
    });
  });

  describe("remove", () => {
    it("should remove an entry with an inverse that inserts it again", () => {
      const prev = createTask();
      const { next, inverse } = task.reduceAll(prev, [
        task.remove({ path: ["config", "channels"], key: "a" }),
      ]);
      expect(channelKeys(next)).toEqual(["b"]);
      expect(task.reduceAll(next, inverse).next).toEqual(prev);
    });
  });

  describe("move", () => {
    it("should move an entry to the front", () => {
      const { next } = task.reduceAll(createTask(), [
        task.move({ path: ["config", "channels"], key: "b" }),
      ]);
      expect(channelKeys(next)).toEqual(["b", "a"]);
    });
  });

  describe("create", () => {
    it("should replace the task with the created task", () => {
      const created = { ...createTask(), name: "Created", configHash: "h3" };
      const { next } = task.reduceAll(createTask(), [task.create({ task: created })]);
      expect(next).toEqual(created);
    });
  });
});

describe("task.createOf", () => {
  it("should return the created task without its status", () => {
    const created = task.payloadZ().parse({
      ...createTask(),
      status: {
        key: "task:1",
        variant: "success",
        message: "Running",
        time: 0,
        details: { task: KEY, running: true },
      },
    });
    const { status: _, ...expected } = created;
    expect(task.createOf(task.create({ task: created }))).toEqual(expected);
  });

  it("should return undefined for another action", () => {
    expect(
      task.createOf(task.set({ path: ["name"], value: "Renamed" })),
    ).toBeUndefined();
  });
});

describe("undo of an edit after a deploy", () => {
  const CHANNEL = ["config", "channels", "c", "channel"];
  const RAW = ["config", "channels", "c", "raw"];
  const addEntry = task.insert({
    path: ["config", "channels"],
    value: { key: "c", channel: 0 },
  });

  const setup = () => {
    const onError = (e: Error) => {
      throw e;
    };
    const docs = new query.Table<string, task.Payload>({ name: "tasks", onError });
    const epochs = new observe.Observer<number>();
    let sent: { dispatchKey: string; acts: task.Action[] }[] = [];
    let seq = 0;
    const controller = new actions.Controller<string, task.Payload, task.Action>({
      store: docs,
      onError,
      onEpoch: (cb) => epochs.onChange(cb),
      onStreamDown: () => () => {},
      onMissed: () => () => {},
      applied: async () => {},
      reduce: task.reduceAll,
      send: async (_, acts, dispatchKey) => {
        sent.push({ dispatchKey, acts });
        return [];
      },
      createOf: () => undefined,
    });
    epochs.notify(1);
    docs.set(KEY, {
      ...createTask(),
      config: { channels: [] },
    });
    /** Sets a channel key as a deploy does, after the echo of each edit before it. */
    const deploy = (path: string[], value: number) => {
      sent.forEach(({ dispatchKey, acts }) =>
        controller.applyRemote(KEY, ++seq, dispatchKey, acts),
      );
      sent = [];
      controller.applyRemote(KEY, ++seq, "core", [task.set({ path, value })]);
    };
    const entries = () => docs.get(KEY)?.config.channels;
    return { controller, deploy, entries };
  };

  it("should bring back the channel of an added entry on a redo", async () => {
    const { controller, deploy, entries } = setup();
    await controller.dispatch(KEY, [addEntry]);
    deploy(CHANNEL, 7);
    expect(await controller.undo(KEY)).toBe(true);
    expect(entries()).toEqual([]);
    expect(await controller.redo(KEY)).toBe(true);
    expect(entries()).toEqual([{ key: "c", channel: 7 }]);
  });

  it("should keep the channel that a deploy made for a New channel pick", async () => {
    const { controller, deploy, entries } = setup();
    await controller.dispatch(KEY, [addEntry], { unrecorded: true });
    deploy(CHANNEL, 5);
    await controller.dispatch(KEY, [task.set({ path: CHANNEL, value: 0 })]);
    deploy(CHANNEL, 9);
    expect(await controller.undo(KEY)).toBe(false);
    expect(entries()).toEqual([{ key: "c", channel: 9 }]);
  });

  it("should bring back the channel of the raw readings on a redo", async () => {
    const { controller, deploy, entries } = setup();
    await controller.dispatch(KEY, [addEntry], { unrecorded: true });
    deploy(CHANNEL, 5);
    await controller.dispatch(KEY, [task.set({ path: RAW, value: { channel: 0 } })]);
    deploy([...RAW, "channel"], 6);
    expect(await controller.undo(KEY)).toBe(true);
    expect(entries()).toEqual([{ key: "c", channel: 5 }]);
    expect(await controller.redo(KEY)).toBe(true);
    expect(entries()).toEqual([{ key: "c", channel: 5, raw: { channel: 6 } }]);
  });
});
