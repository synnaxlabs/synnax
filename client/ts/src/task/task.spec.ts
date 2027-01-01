// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  binary,
  DataType,
  errors,
  id,
  type MultiSeries,
  sleep,
  type timer,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import * as z from "zod";

import { channel } from "@/channel";
import { framer } from "@/framer";
import type { icd } from "@/icd";
import {
  AccessDeniedError,
  DisconnectedError,
  MultipleFoundError,
  NotCachedError,
  NotFoundError,
  type Synnax,
  type SynnaxParams,
  ValidationError,
} from "@/index";
import { labjack } from "@/labjack";
import { query } from "@/query";
import { rack } from "@/rack";
import { resource } from "@/resource";
import type { secret } from "@/secret";
import type { status } from "@/status";
import { task } from "@/task";
import {
  countRequests,
  createProxiedTestClient,
  createTestClient,
  createTestClientWithPolicy,
  expectLive,
  holdResponses,
  readsChannelSlots,
  RECONCILE_RETRY,
  recordResponses,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();
const writer = createTestClient();

const parseCommands = (series: MultiSeries): task.Command[] =>
  series.toStrings().map((s) => binary.JSON_CODEC.decodeString(s, task.commandZ));

const statusKeyOf = (owner: resource.ID): status.Key => {
  const held = client.statuses.ownedBy(owner);
  if (held == null) throw new Error(`${resource.idToString(owner)} holds no status`);
  return held.key;
};

/** @returns a success status of the task that says it is stopped on the rack. */
const createStoppedStatus = (t: task.Task, rackKey: rack.Key): task.Status => ({
  key: statusKeyOf(task.resourceID(t.key)),
  owner: task.resourceID(t.key),
  name: "test",
  variant: "success",
  labels: [],
  details: { running: false, cmd: "", configHash: "", rack: rackKey, data: undefined },
  message: "test",
  description: "",
  time: TimeStamp.now(),
});

// A routing key is the key of a secret, which must exist when a config names it.
const createRoutingKey = async (): Promise<secret.Key> =>
  (
    await client.secrets.create({
      name: `Routing key ${id.create()}`,
      source: "stored",
      value: "rk",
    })
  ).key;
const ROUTING_KEY = await createRoutingKey();
const OTHER_ROUTING_KEY = await createRoutingKey();

// Mirrors the deadline the task client gives an unanswered command.
const COMMAND_DEADLINE = TimeSpan.seconds(10);

interface ManualTimer extends timer.Timer {
  span: TimeSpan;
  /** Expires the timer, unless it was cancelled. */
  expire: () => void;
}

/** Starts timers that expire only when a spec expires them. */
const createManualTimer = () => {
  const timers: ManualTimer[] = [];
  const pending: Array<() => void> = [];
  const start: timer.Start = (span) => {
    const { promise, resolve } = Promise.withResolvers<void>();
    let cancelled = false;
    timers.push({
      span: new TimeSpan(span),
      expired: promise,
      cancel: () => {
        cancelled = true;
      },
      expire: () => {
        if (!cancelled) resolve();
      },
    });
    pending.splice(0).forEach((notify) => notify());
    return timers[timers.length - 1];
  };
  /** Resolves with the timer started at the index, once it starts. */
  const started = async (index: number): Promise<ManualTimer> => {
    while (timers.length <= index) {
      const { promise, resolve } = Promise.withResolvers<void>();
      pending.push(resolve);
      await promise;
    }
    return timers[index];
  };
  return { start, started };
};

describe("Task", async () => {
  const testRack = await client.racks.create({ name: "test" });
  // The Core refuses an alert config that names a status it does not hold.
  await client.statuses.set(
    ["st1", "st-a", "st-b"].map((key) => ({
      key,
      name: key,
      variant: "info" as const,
      message: key,
    })),
  );
  describe("create", () => {
    it("should create a task on a rack", async () => {
      const m = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(m.key).not.toHaveLength(0);
      expect(m.rack).toBe(testRack.key);
    });
    it("should reject a task with an unknown type", async () => {
      await expect(
        testRack.createTask({
          name: `test ${id.create()}`,
          config: {},
          type: "made_up_type",
        }),
      ).rejects.toThrow("unknown task type");
    });
    it("should create a task with a config", async () => {
      const config = {
        routingKey: ROUTING_KEY,
        autoStart: true,
        alerts: [{ key: "a1", status: "st1" }],
      };
      const m = await testRack.createTask({
        name: `test ${id.create()}`,
        config,
        type: "pagerduty_alert",
      });
      expect(m.config).toMatchObject({
        routingKey: ROUTING_KEY,
        autoStart: true,
        alerts: [{ key: "a1", status: "st1" }],
      });
      expect(m.config.key).toBeTypeOf("string");
    });
    it("should create a task with a custom status", async () => {
      const key = uuid.create();
      const customStatus: task.New["status"] = {
        name: "Status",
        variant: "success",
        message: "Custom task status",
        description: "Task is running",
        details: { running: true, data: { customData: true } },
      };
      const m = await testRack.createTask({
        key,
        name: `task-with-status ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
        status: customStatus,
      });
      expect(m.key).not.toHaveLength(0);
      const retrieved = await client.tasks.retrieve({
        key: m.key,
        includeStatus: true,
      });
      expect(retrieved.status).toBeDefined();
      expect(retrieved.status?.variant).toBe("success");
      expect(retrieved.status?.message).toBe("Custom task status");
      expect(retrieved.status?.description).toBe("Task is running");
      expect(retrieved.status?.owner).toEqual(task.resourceID(m.key));
      expect(retrieved.status?.details?.running).toBe(true);
    });
  });
  describe("update", () => {
    it("should refuse a task whose key exists and keep the stored task", async () => {
      const m = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      // Exclude status and internal - these have different input/output types
      const { status: _, internal: __, ...taskFields } = m;
      const create = client.tasks.create({
        ...taskFields,
        name: `updated ${id.create()}`,
      });
      await expect(create).rejects.toThrow(ValidationError);
      await expect(create).rejects.toThrow(`task ${m.key} already exists`);
      const retrieved = await createTestClient().tasks.retrieve(m.key);
      expect(retrieved.name).toBe(m.name);
    });
  });
  describe("rename", () => {
    it("should keep a rename that lands before an older fetch by name", async () => {
      const m = await testRack.createTask({
        name: `task-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.tasks.retrieve(m.key);
      local.statuses.store.delete(statusKeyOf(task.resourceID(m.key)));
      const { responded, release } = holdResponses(local, "/task/retrieve");
      const fetching = local.tasks.retrieve({ name: m.name });
      await responded;
      const name = `task-renamed-${id.create()}`;
      await client.tasks.rename(m.key, name);
      await expect
        .poll(() => expectLive(local.tasks.watch(m.key).getCached()).name)
        .toBe(name);
      release();
      await fetching;
      expect(expectLive(local.tasks.watch(m.key).getCached()).name).toBe(name);
    });
    it("should rename a task and keep its config", async () => {
      const m = await testRack.createTask({
        name: `task-rename ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const renamed = `task-renamed ${id.create()}`;
      await client.tasks.rename(m.key, renamed);
      const retrieved = await createTestClient().tasks.retrieve(m.key);
      expect(retrieved.name).toBe(renamed);
      expect(retrieved.type).toBe("pagerduty_alert");
      expect(retrieved.config).toEqual(m.config);
    });
    it("should update the cache of another client", async () => {
      const name = `task-rename-remote ${id.create()}`;
      const m = await testRack.createTask({
        name,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect((await client.tasks.retrieve(m.key)).name).toBe(name);
      const renamed = `task-renamed-${id.create()}`;
      await waitForStreamLive(client.connection);
      await writer.tasks.rename(m.key, renamed);
      await expect
        .poll(async () => (await client.tasks.retrieve(m.key)).name)
        .toBe(renamed);
    });
    it("should reject an empty name", async () => {
      const name = `task-rename-empty ${id.create()}`;
      const m = await testRack.createTask({
        name,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      await expect(client.tasks.rename(m.key, "")).rejects.toThrow();
      expect((await createTestClient().tasks.retrieve(m.key)).name).toBe(name);
    });
  });
  describe("configure", () => {
    it("should create a task that does not exist", async () => {
      const name = `task-configure-new ${id.create()}`;
      const key = uuid.create();
      const configured = await client.tasks.configure({
        key,
        name,
        rack: testRack.key,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(configured.key).toBe(key);
      const retrieved = await createTestClient().tasks.retrieve(key);
      expect(retrieved.name).toBe(name);
      expect(retrieved.rack).toBe(testRack.key);
    });
    it("should create a task with no key", async () => {
      const name = `task-configure-no-key ${id.create()}`;
      const configured = await client.tasks.configure({
        name,
        rack: testRack.key,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(configured.key).not.toHaveLength(0);
      const retrieved = await createTestClient().tasks.retrieve(configured.key);
      expect(retrieved.name).toBe(name);
    });
    it("should set the name and config of a task that exists", async () => {
      const name = `task-configure-updated ${id.create()}`;
      const m = await testRack.createTask({
        name: `task-configure-old ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const configured = await client.tasks.configure({
        key: m.key,
        name,
        config: { routingKey: OTHER_ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(configured.key).toBe(m.key);
      expect(configured.name).toBe(name);
      const retrieved = await createTestClient().tasks.retrieve(m.key);
      expect(retrieved.name).toBe(name);
      expect(retrieved.config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
      expect(retrieved.rack).toBe(testRack.key);
    });
    it("should set the rack of a task that exists", async () => {
      const other = await client.racks.create({ name: "task-configure-rack" });
      const m = await testRack.createTask({
        name: `task-configure-move ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const { key, name, config, type } = m;
      await client.tasks.configure({ key, name, config, type, rack: other.key });
      expect((await createTestClient().tasks.retrieve(m.key)).rack).toBe(other.key);
    });
    describe("channel folder", () => {
      const createFolder = async () =>
        await client.groups.create({ name: `Folder ${id.create()}`, scope: "channel" });
      const base = () => ({
        name: `task-configure-folder ${id.create()}`,
        rack: testRack.key,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const storedFolder = async (key: task.Key) =>
        (await createTestClient().tasks.retrieve(key)).channelGroup;

      it("should set each folder that the caller gives", async () => {
        const [first, second] = [await createFolder(), await createFolder()];
        const { key } = await client.tasks.configure({
          ...base(),
          channelGroup: first.key,
        });
        expect(await storedFolder(key)).toBe(first.key);
        await client.tasks.configure({ ...base(), key, channelGroup: second.key });
        expect(await storedFolder(key)).toBe(second.key);
      });
      it("should keep a folder that another user set after the read", async () => {
        const [first, second] = [await createFolder(), await createFolder()];
        const held = await client.tasks.configure({
          ...base(),
          channelGroup: first.key,
        });
        await writer.tasks.configure({
          ...base(),
          key: held.key,
          channelGroup: second.key,
        });
        await client.tasks.configure(held);
        expect(await storedFolder(held.key)).toBe(second.key);
      });
      it("should create a task that was deleted after the read in its folder", async () => {
        const folder = await createFolder();
        const held = await client.tasks.configure({
          ...base(),
          channelGroup: folder.key,
        });
        await client.tasks.delete(held.key);
        await client.tasks.configure(held);
        expect(await storedFolder(held.key)).toBe(folder.key);
      });
      it("should save a task whose folder was deleted after the read", async () => {
        const folder = await createFolder();
        const held = await client.tasks.configure({
          ...base(),
          channelGroup: folder.key,
        });
        await writer.groups.delete(folder.key);
        held.config = { routingKey: OTHER_ROUTING_KEY };
        const { config } = await client.tasks.configure(held);
        expect(config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
        expect(await storedFolder(held.key)).toBeUndefined();
      });
    });
    describe("with schemas", () => {
      const schemas = {
        type: z.literal("pagerduty_alert"),
        config: z.object({ routingKey: z.string() }),
        statusData: z.unknown(),
      };
      it("should create a typed task", async () => {
        const configured = await client.tasks.configure(
          {
            key: uuid.create(),
            name: `task-configure-typed-new ${id.create()}`,
            rack: testRack.key,
            config: { routingKey: ROUTING_KEY },
            type: "pagerduty_alert",
          },
          schemas,
        );
        expect(configured.config.routingKey).toBe(ROUTING_KEY);
      });
      it("should update a typed task", async () => {
        const name = `task-configure-typed-updated ${id.create()}`;
        const m = await testRack.createTask({
          name: `task-configure-typed-old ${id.create()}`,
          config: { routingKey: ROUTING_KEY },
          type: "pagerduty_alert",
        });
        const configured = await client.tasks.configure(
          {
            key: m.key,
            name,
            config: { routingKey: OTHER_ROUTING_KEY },
            type: "pagerduty_alert",
          },
          schemas,
        );
        expect(configured.name).toBe(name);
        expect(configured.config.routingKey).toBe(OTHER_ROUTING_KEY);
      });
      it("should refuse a config that does not fit the schema before a send", async () => {
        const name = `task-configure-typed-invalid ${id.create()}`;
        const m = await testRack.createTask({
          name,
          config: { routingKey: ROUTING_KEY },
          type: "pagerduty_alert",
        });
        await expect(
          client.tasks.configure(
            {
              key: m.key,
              name: `task-configure-typed-renamed ${id.create()}`,
              config: { routingKey: 1 } as never,
              type: "pagerduty_alert",
            },
            schemas,
          ),
        ).rejects.toThrow();
        const stored = await createTestClient().tasks.retrieve(m.key);
        expect(stored.name).toBe(name);
      });
    });
    it("should save the same new task from two calls at once", async () => {
      const key = uuid.create();
      const save = async (name: string) =>
        await client.tasks.configure({
          key,
          name,
          rack: testRack.key,
          config: { routingKey: ROUTING_KEY },
          type: "pagerduty_alert",
        });
      const saved = await Promise.all([
        save("task-configure-a"),
        save("task-configure-b"),
      ]);
      expect(saved.map((t) => t.key)).toEqual([key, key]);
    });
    it("should create a task with the nil key", async () => {
      const configured = await client.tasks.configure({
        key: uuid.ZERO,
        name: `task-configure-nil-key ${id.create()}`,
        rack: testRack.key,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(configured.key).not.toBe(uuid.ZERO);
    });
    it("should reject a config that does not fit the task type", async () => {
      const m = await testRack.createTask({
        name: `task-configure-invalid ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      await expect(
        client.tasks.configure({
          key: m.key,
          name: m.name,
          config: { routingKey: uuid.create() },
          type: "pagerduty_alert",
        }),
      ).rejects.toThrow();
      const retrieved = await createTestClient().tasks.retrieve(m.key);
      expect(retrieved.config).toMatchObject({ routingKey: ROUTING_KEY });
    });
    describe("channels", () => {
      const createDevice = async () =>
        await client.labjack.devices.create({
          rack: testRack.key,
          name: `LabJack ${id.create()}`,
          serial: Math.floor(Math.random() * 0xfffffffe) + 1,
          connection: "LJM_ctUSB",
          model: "t7",
          identifier: `lj_${id.create().slice(0, 8).toLowerCase()}`,
        });
      const analog = (key: string, port: string, extra: object = {}) => ({
        type: "analog",
        key,
        port,
        ...extra,
      });
      const channelsOf = (t: task.Task) =>
        (t.config as { channels: { channel: number }[] }).channels.map(
          ({ channel }) => channel,
        );

      it("should make a channel for each entry of a new task that has none", async () => {
        const dev = await createDevice();
        const configured = await client.tasks.configure({
          name: `task-provision-new ${id.create()}`,
          type: "labjack_read",
          config: {
            device: dev.key,
            channels: [analog("a", "AIN0"), analog("b", "AIN1", { disabled: true })],
          },
        });
        const [made, skipped] = channelsOf(configured);
        expect(skipped).toBe(0);
        const ch = await client.channels.retrieve(made);
        expect(ch.handle).toBe(`${dev.identifier}_ain0`);
        expect(configured.rack).toBe(testRack.key);
      });

      it("should keep the channels of a stored task and make the missing ones", async () => {
        const dev = await createDevice();
        const base = {
          name: `task-provision-stored ${id.create()}`,
          type: "labjack_read",
        };
        const first = await client.tasks.configure({
          ...base,
          config: { device: dev.key, channels: [analog("a", "AIN0")] },
        });
        const [kept] = channelsOf(first);
        const second = await client.tasks.configure({
          ...base,
          key: first.key,
          config: {
            device: dev.key,
            channels: [analog("a", "AIN0", { channel: kept }), analog("b", "AIN1")],
          },
        });
        const [a, b] = channelsOf(second);
        expect(a).toBe(kept);
        expect((await client.channels.retrieve(b)).handle).toBe(
          `${dev.identifier}_ain1`,
        );
      });

      it("should make new channels in the folder of the task", async () => {
        const dev = await createDevice();
        const folder = await client.groups.create({
          name: `task-folder ${id.create()}`,
          scope: "channel",
        });
        const configured = await client.tasks.configure({
          name: `task-provision-folder ${id.create()}`,
          type: "labjack_read",
          channelGroup: folder.key,
          config: { device: dev.key, channels: [analog("a", "AIN0")] },
        });
        expect(configured.channelGroup).toBe(folder.key);
        const [made] = channelsOf(configured);
        expect((await client.channels.retrieve(made)).group).toBe(folder.key);
      });

      it("should make a new channel in the folder that its name gives", async () => {
        const dev = await createDevice();
        const folder = `folder_${id.create()}`.toLowerCase();
        const configured = await client.tasks.configure({
          name: `task-provision-path ${id.create()}`,
          type: "labjack_read",
          config: {
            device: dev.key,
            channels: [
              analog("a", "AIN0", { name: `${folder}.fuel.level` }),
              analog("b", "AIN1", { name: `${folder}.fuel.` }),
            ],
          },
        });
        const made = await client.channels.lookUp(channelsOf(configured), {
          includePath: true,
        });
        expect(made.map(({ path }) => path)).toEqual([
          `${folder}.fuel.level`,
          `${folder}.fuel.${dev.identifier}_ain1`,
        ]);
      });

      it("should keep neither the edit nor a channel when a provision fails", async () => {
        const dev = await createDevice();
        const first = await client.tasks.configure({
          name: `task-provision-refused ${id.create()}`,
          type: "labjack_read",
          config: { device: dev.key, channels: [analog("a", "AIN0")] },
        });
        const [kept] = channelsOf(first);
        const missing = `missing_${id.create()}`;
        await expect(
          client.tasks.provision(
            first.key,
            task.set({
              path: ["config", "channels"],
              value: [
                analog("a", "AIN0", { channel: kept }),
                analog("b", "AIN1", { channel: kept }),
                analog("c", "AIN2", { name: missing }),
              ],
            }),
          ),
        ).rejects.toThrow("both use channel");
        const stored = await createTestClient().tasks.retrieve(first.key);
        expect(channelsOf(stored)).toEqual([kept]);
        await expect(client.channels.retrieve(missing)).rejects.toThrow(NotFoundError);
      });

      it("should throw a NotFoundError when a provision names no task", async () => {
        await expect(client.tasks.provision(uuid.create())).rejects.toThrow(
          NotFoundError,
        );
      });

      it.each([
        { samples: "keep the unit of", correctUnits: undefined, units: ["psi", "V"] },
        { samples: "correct the unit of", correctUnits: true, units: ["V"] },
      ])("should $samples the stored samples", async ({ correctUnits, units }) => {
        const dev = await createDevice();
        const pressure = await client.channels.create({
          name: `pressure_${id.create()}`,
          dataType: "float64",
          virtual: true,
        });
        await client.channels.dispatch(pressure.key, channel.setUnit({ unit: "psi" }));
        const t = await testRack.createTask({
          name: `task-provision-unit ${id.create()}`,
          type: "labjack_read",
          config: {
            device: dev.key,
            channels: [analog("a", "AIN0", { channel: pressure.key })],
          },
        });
        await client.tasks.provision(t.key, [], { correctUnits });
        const moved = await createTestClient().channels.retrieve(pressure.key);
        expect(moved.unit).toBe("V");
        expect(Object.values(moved.units ?? {}).sort()).toEqual(units.sort());
      });

      it("should send a start to a task that a deploy refuses", async () => {
        const text = await client.channels.create({
          name: `text_${id.create()}`,
          dataType: "string",
          virtual: true,
        });
        const dev = await createDevice();
        const t = await testRack.createTask({
          name: `task-start-refused ${id.create()}`,
          type: "labjack_read",
          config: {
            device: dev.key,
            channels: [analog("a", "AIN0", { channel: text.key })],
          },
        });
        await expect(client.tasks.provision(t.key)).rejects.toThrow("holds string");
        const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        const key = await client.tasks.executeCommand({ task: t.key, type: "start" });
        await expect
          .poll(async () =>
            parseCommands((await streamer.read()).get(task.COMMAND_CHANNEL_NAME)),
          )
          .toContainEqual(expect.objectContaining({ key, task: t.key, type: "start" }));
        streamer.close();
      });

      describe("channel slots", () => {
        const CHANNEL = "config.channels.a.channel";
        // Longer than the wait for a burst of changes to end.
        const QUIET = TimeSpan.milliseconds(500);

        const createRead = async (extra: object = {}) => {
          const dev = await createDevice();
          const { key } = await testRack.createTask({
            name: `task-slots ${id.create()}`,
            type: "labjack_read",
            config: { device: dev.key, channels: [analog("a", "AIN0", extra)] },
          });
          return { key, dev };
        };

        const setPort = async (key: task.Key, value: string, as = client) =>
          await as.tasks.dispatch(
            key,
            task.set({ path: ["config", "channels", "a", "port"], value }),
          );

        const setIdentifier = async (
          device: string,
          value = id.create().toLowerCase(),
        ) => {
          await client.labjack.devices.dispatch(
            device,
            labjack.device.set({ path: ["identifier"], value }),
          );
          return value;
        };

        /** @returns the name of the first channel in the last answer about the task. */
        const heldName = (reader: Synnax, key: task.Key): string | null => {
          const answer = reader.tasks.channelSlots.watch(key).getCached();
          return query.isLive(answer) ? (answer?.slots[CHANNEL]?.name ?? null) : null;
        };

        /** Creates a task, and a client that holds the first answer about its slots. */
        const createReader = async (params?: Partial<SynnaxParams>) => {
          const reader = createTestClient(params);
          await waitForStreamLive(reader.connection);
          const { key, dev } = await createRead();
          await reader.tasks.retrieve(key);
          // The stream brings the new device, which counts as a change to it.
          const identifierHeld = () => {
            const held = reader.labjack.devices.watch(dev.key).getCached();
            return query.isLive(held) ? held.identifier : null;
          };
          await expect.poll(identifierHeld).toBe(dev.identifier);
          const { channelSlots } = reader.tasks;
          const subscribe = (handler = () => {}) => {
            const stop = channelSlots.watch(key).onChange(handler);
            onTestFinished(stop);
            return stop;
          };
          const nameHeld = () => heldName(reader, key);
          return {
            reader,
            key,
            dev,
            channelSlots,
            subscribe,
            nameHeld,
            identifierHeld,
          };
        };

        /** Counts the reads of channel slots that reader sends from now on. */
        const countReads = (reader: Synnax) => {
          const send = spyOnSend(reader);
          onTestFinished(() => send.mockRestore());
          return () =>
            send.mock.calls.filter(([target, req]) => readsChannelSlots(target, req))
              .length;
        };

        it("should name the channels that the next deploy makes", async () => {
          const { key, dev } = await createRead({ raw: {} });
          const answer = await client.tasks.channelSlots.retrieve(key);
          const slots = Object.values(answer?.slots ?? {});
          expect(slots.map(({ path, name }) => ({ path, name }))).toEqual([
            {
              path: ["config", "channels", "a", "channel"],
              name: `${dev.identifier}_ain0`,
            },
            {
              path: ["config", "channels", "a", "raw", "channel"],
              name: `${dev.identifier}_ain0_raw`,
            },
          ]);
          expect(slots[0].accepts.some((t) => t.equals(DataType.FLOAT32))).toBe(true);
        });

        it("should give the path of a slot in the form that a dispatch takes", async () => {
          const dev = await createDevice();
          const { key } = await testRack.createTask({
            name: `task-slots-output ${id.create()}`,
            type: "labjack_write",
            config: {
              device: dev.key,
              channels: [{ type: "analog", key: "a", port: "DAC0" }],
            },
          });
          const answer = await client.tasks.channelSlots.retrieve(key);
          const slots = Object.values(answer?.slots ?? {});
          expect(slots.map(({ path }) => path.at(-1))).toEqual(
            expect.arrayContaining(["cmdChannel", "stateChannel"]),
          );
        });

        it("should return no slots for a config that cannot deploy", async () => {
          const { key } = await testRack.createTask({
            name: `task-slots-draft ${id.create()}`,
            type: "labjack_read",
            config: { channels: [analog("a", "AIN0")] },
          });
          expect(await client.tasks.channelSlots.retrieve(key)).toBeNull();
        });

        it("should throw a NotFoundError for the slots of no task", async () => {
          await expect(
            client.tasks.channelSlots.retrieve(uuid.create()),
          ).rejects.toThrow(NotFoundError);
        });

        it("should answer a client that does not hold the task", async () => {
          const { key, dev } = await createRead();
          const answer = await createTestClient().tasks.channelSlots.retrieve(key);
          expect(answer?.slots[CHANNEL].name).toBe(`${dev.identifier}_ain0`);
        });

        it("should keep the last answer until one that has slots", async () => {
          const { key, dev } = await createRead();
          const name = `${dev.identifier}_ain0`;
          expect(heldName(client, key)).toBeNull();
          await client.tasks.channelSlots.retrieve(key);
          expect(heldName(client, key)).toBe(name);
          await client.tasks.dispatch(
            key,
            task.remove({ path: ["config"], key: "device" }),
          );
          await client.tasks.channelSlots.retrieve(key);
          expect(heldName(client, key)).toBe(name);
          await client.tasks.dispatch(key, [
            task.set({ path: ["config", "device"], value: dev.key }),
            task.set({ path: ["config", "channels", "a", "port"], value: "AIN1" }),
          ]);
          await client.tasks.channelSlots.retrieve(key);
          expect(heldName(client, key)).toBe(`${dev.identifier}_ain1`);
        });

        it("should drop the answer when any client deletes the task", async () => {
          const { reader, key, channelSlots, nameHeld } = await createReader();
          await channelSlots.retrieve(key);
          const late = holdResponses(reader, readsChannelSlots);
          const answer = channelSlots.retrieve(key);
          await late.responded;
          await client.tasks.delete(key);
          await expect.poll(nameHeld).toBeNull();
          late.release();
          expect(await answer).toBeNull();
          expect(nameHeld()).toBeNull();
        });

        it("should drop the answer when the cache resets", async () => {
          const CACHE = "cache";
          const { reader, key, channelSlots, nameHeld } = await createReader();
          await channelSlots.retrieve(key);
          expect(nameHeld()).not.toBeNull();
          await reader[CACHE].reset();
          expect(nameHeld()).toBeNull();
        });

        describe("while someone subscribes", () => {
          it("should read again for a subscriber that comes back", async () => {
            const { key, dev, channelSlots, subscribe, ...held } = await createReader();
            await channelSlots.retrieve(key);
            const identifier = await setIdentifier(dev.key);
            await expect.poll(held.identifierHeld).toBe(identifier);
            subscribe();
            expect(held.nameHeld()).toBe(`${dev.identifier}_ain0`);
            await expect.poll(held.nameHeld).toBe(`${identifier}_ain0`);
          });

          it("should read again after an edit of the task by another client", async () => {
            const { key, dev, channelSlots, subscribe, nameHeld } =
              await createReader();
            subscribe();
            await channelSlots.retrieve(key);
            await setPort(key, "AIN5");
            await expect.poll(nameHeld).toBe(`${dev.identifier}_ain5`);
          });

          it("should follow the device that the config names now", async () => {
            const { reader, key, dev, channelSlots, subscribe, nameHeld } =
              await createReader();
            const next = await createDevice();
            subscribe();
            await channelSlots.retrieve(key);
            await client.tasks.dispatch(
              key,
              task.set({ path: ["config", "device"], value: next.key }),
            );
            await expect.poll(nameHeld).toBe(`${next.identifier}_ain0`);
            await reader.labjack.devices.retrieve([dev.key, next.key]);
            const identifier = await setIdentifier(next.key);
            await expect.poll(nameHeld).toBe(`${identifier}_ain0`);
          });

          it("should follow a channel that takes the name, and its delete", async () => {
            const { key, dev, channelSlots, subscribe, nameHeld } =
              await createReader();
            subscribe();
            await channelSlots.retrieve(key);
            const name = `${dev.identifier}_ain0`;
            const { key: taken } = await client.channels.create({
              name,
              dataType: "float32",
            });
            await expect.poll(nameHeld).toBe(`${name}_2`);
            await client.channels.delete(taken);
            await expect.poll(nameHeld).toBe(name);
          });

          it("should follow a folder that takes the path of the channel", async () => {
            const { key, channelSlots, subscribe, nameHeld } = await createReader();
            subscribe();
            await channelSlots.retrieve(key);
            const folder = await client.groups.create({
              name: `slots_${id.create()}`,
              scope: "channel",
            });
            await client.channels.create({
              name: "level",
              dataType: "float32",
              group: folder.key,
            });
            const taken = `slots_${id.create()}`.toLowerCase();
            await client.tasks.dispatch(
              key,
              task.set({
                path: ["config", "channels", "a", "name"],
                value: `${taken}.level`,
              }),
            );
            await expect.poll(nameHeld).toBe(`${taken}.level`);
            await client.groups.rename(folder.key, taken);
            await expect.poll(nameHeld).toBe(`${taken}.level_2`);
          });

          it("should end at the newest config when edits come during a read", async () => {
            const { reader, key, dev, channelSlots, subscribe, nameHeld } =
              await createReader();
            const seen: (string | null)[] = [];
            await channelSlots.retrieve(key);
            subscribe(() => seen.push(nameHeld()));
            let [open, mostOpen] = [0, 0];
            const TRANSPORT = "transport";
            const { unary } = reader[TRANSPORT];
            const send = unary.send.bind(unary);
            const spy = vi.spyOn(unary, "send").mockImplementation(async (...args) => {
              if (!readsChannelSlots(args[0], args[1])) return await send(...args);
              mostOpen = Math.max(mostOpen, ++open);
              const res = await send(...args);
              await sleep.sleep(TimeSpan.milliseconds(150));
              open--;
              return res;
            });
            onTestFinished(() => spy.mockRestore());
            for (let port = 1; port <= 8; port++) {
              await setPort(key, `AIN${port}`, reader);
              await sleep.sleep(TimeSpan.milliseconds(60));
            }
            await expect.poll(nameHeld).toBe(`${dev.identifier}_ain8`);
            await sleep.sleep(QUIET);
            expect(nameHeld()).toBe(`${dev.identifier}_ain8`);
            expect(mostOpen).toBe(1);
            // No answer goes back to an earlier config, and none empties the name.
            expect(seen).toEqual([...seen].sort());
            expect(seen).not.toContain(null);
          });

          it("should report no error when another client deletes the task", async () => {
            const handleError = vi.fn();
            const { reader, key, channelSlots, subscribe, nameHeld } =
              await createReader({ onInternalError: handleError });
            subscribe();
            await channelSlots.retrieve(key);
            await client.tasks.delete(key);
            await expect.poll(nameHeld).toBeNull();
            const reads = countReads(reader);
            await client.channels.create({ name: id.create(), dataType: "float32" });
            await expect.poll(reads).toBeGreaterThan(0);
            await expect(channelSlots.retrieve(key)).rejects.toThrow(NotFoundError);
            expect(handleError).not.toHaveBeenCalled();
          });

          it.each([
            ["the device", [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID]],
            ["any channel", []],
          ])(
            "should name the channels for a user who cannot read %s",
            async (_, objects) => {
              const held = await client.channels.create({
                name: id.create(),
                dataType: "float32",
              });
              const dev = await createDevice();
              const { key } = await testRack.createTask({
                name: `task-slots-policy ${id.create()}`,
                type: "labjack_read",
                config: {
                  device: dev.key,
                  channels: [
                    analog("a", "AIN0"),
                    analog("b", "AIN1", { channel: held.key }),
                  ],
                },
              });
              const handleError = vi.fn();
              const reader = await createTestClientWithPolicy(
                client,
                {
                  name: "slots",
                  objects: [task.resourceID(key), ...objects],
                  actions: ["retrieve"],
                },
                handleError,
              );
              await expect(reader.labjack.devices.retrieve(dev.key)).rejects.toThrow(
                AccessDeniedError,
              );
              await reader.tasks.retrieve(key);
              const { channelSlots } = reader.tasks;
              onTestFinished(channelSlots.watch(key).onChange(() => {}));
              const read = async () =>
                (await channelSlots.retrieve(key))?.slots[CHANNEL]?.name;
              expect(await read()).toBe(`${dev.identifier}_ain0`);
              await setPort(key, "AIN5");
              await expect.poll(read).toBe(`${dev.identifier}_ain5`);
              expect(heldName(reader, key)).toBe(`${dev.identifier}_ain5`);
              expect(handleError).not.toHaveBeenCalled();
            },
          );
        });
      });
    });
  });
  describe("retrieve", () => {
    it("retrieves a task by its name", async () => {
      const created = await testRack.createTask({
        name: `named-task-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved = await client.tasks.retrieve(created.name);
      expect(retrieved.key).toEqual(created.key);
    });

    it(
      "coalesces concurrent single retrieves into one request",
      { retry: RECONCILE_RETRY },
      async () => {
        const created = [
          await testRack.createTask({
            name: `coalesce-a ${id.create()}`,
            config: { routingKey: ROUTING_KEY },
            type: "pagerduty_alert",
          }),
          await testRack.createTask({
            name: `coalesce-b ${id.create()}`,
            config: { routingKey: ROUTING_KEY },
            type: "pagerduty_alert",
          }),
        ];
        const local = createTestClient();
        const count = await countRequests(local);
        const res = await Promise.all(
          created.map(async ({ key }) => await local.tasks.retrieve(key)),
        );
        expect(res.map(({ key }) => key)).toEqual(created.map(({ key }) => key));
        expect(count.to("/task/retrieve")).toHaveLength(1);
      },
    );

    it("does not reject concurrent retrieves when a key in the window is missing", async () => {
      const created = await testRack.createTask({
        name: `isolation ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const local = createTestClient();
      await local.connect();
      const [ok, missing] = await Promise.allSettled([
        local.tasks.retrieve(created.key),
        local.tasks.retrieve(uuid.create()),
      ]);
      expect(ok.status).toEqual("fulfilled");
      expect(missing.status).toEqual("rejected");
      if (missing.status === "rejected")
        expect(NotFoundError.matches(missing.reason)).toBe(true);
    });

    it("should treat a missing key as a non-match", async () => {
      const created = await testRack.createTask({
        name: `present ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved = await createTestClient().tasks.retrieve({
        key: [created.key, uuid.create()],
      });
      expect(retrieved.map(({ key }) => key)).toEqual([created.key]);
    });

    it("should retrieve the tasks whose config uses an ICD", async () => {
      const createICD = async () =>
        await client.icds.create({
          name: `Plant ${id.create()}`,
          messages: [{ name: "Setpoint", payload: { format: "json", fields: [] } }],
        });
      const createUsing = async (ic: icd.ICD) =>
        await testRack.createTask({
          name: `Setpoints ${id.create()}`,
          type: "kafka_write",
          config: {
            targets: [
              {
                key: "plant",
                topic: "plant",
                icd: ic.key,
                message: { message: ic.messages[0].key },
              },
            ],
          },
        });
      const used = await createICD();
      const first = await createUsing(used);
      const second = await createUsing(used);
      await createUsing(await createICD());
      const retrieved = await client.tasks.retrieve({ icds: [used.key] });
      expect(retrieved.map(({ key }) => key).sort()).toEqual(
        [first.key, second.key].sort(),
      );
    });

    describe("by device", () => {
      const createDevice = async () =>
        await client.labjack.devices.create({
          rack: testRack.key,
          name: `LabJack ${id.create()}`,
          serial: Math.floor(Math.random() * 0xfffffffe) + 1,
          connection: "LJM_ctUSB",
          model: "t7",
        });
      const createReading = async ({ key }: labjack.device.Device) =>
        await testRack.createTask({
          name: `Read ${id.create()}`,
          type: "labjack_read",
          config: { device: key },
        });
      const using = ({ key }: labjack.device.Device) => ({
        where: { devices: [labjack.device.resourceID(key)] },
      });

      it("should retrieve the tasks whose config uses the device", async () => {
        const [left, right] = [await createDevice(), await createDevice()];
        const reading = await createReading(left);
        await createReading(right);
        const retrieved = await client.tasks.retrieve(using(left));
        expect(retrieved.map(({ key }) => key)).toEqual([reading.key]);
      });

      // The reader is another session, which hears of the change from the Core.
      it("should follow a task that moves to another device", async () => {
        const [left, right] = [await createDevice(), await createDevice()];
        const reading = await createReading(left);
        const reader = createTestClient();
        onTestFinished(async () => await reader.close());
        await reader.connect();
        await waitForStreamLive(reader.connection);
        const watch = async (device: labjack.device.Device) => {
          const live = reader.tasks.watch(using(device));
          onTestFinished(live.onChange(() => {}));
          await live.retrieve();
          return () => live.getCached()?.records.map(({ key }) => key);
        };
        const [onLeft, onRight] = [await watch(left), await watch(right)];
        expect(onLeft()).toEqual([reading.key]);
        expect(onRight()).toEqual([]);
        await client.tasks.configure({
          key: reading.key,
          name: reading.name,
          type: "labjack_read",
          config: { device: right.key },
        });
        await expect.poll(onRight).toEqual([reading.key]);
        await expect.poll(onLeft).toEqual([]);
      });
    });

    it("should retrieve a task by its key", async () => {
      const m = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved = await client.tasks.retrieve(m.key);
      expect(retrieved.key).toBe(m.key);
      expect(retrieved.name).toBe(m.name);
      expect(retrieved.config).toMatchObject({ routingKey: ROUTING_KEY });
      expect(retrieved.type).toBe("pagerduty_alert");
    });

    it("should retrieve tasks by a key list in key order", async () => {
      const t1 = await testRack.createTask({
        name: `t1 ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const t2 = await testRack.createTask({
        name: `t2 ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved = await client.tasks.retrieve([t2.key, t1.key]);
      expect(retrieved.map(({ key }) => key)).toEqual([t2.key, t1.key]);
    });

    it("should throw a NotFoundError for a missing key in a key list", async () => {
      const t = await testRack.createTask({
        name: `t ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const missing = uuid.create();
      await expect(client.tasks.retrieve([t.key, missing])).rejects.toThrow(
        new NotFoundError(`task with key ${missing} not found`),
      );
    });

    it("should return one task for a plain key beside other fields", async () => {
      const t = await testRack.createTask({
        name: `t ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved: task.Task = await client.tasks.retrieve({
        key: t.key,
        internal: false,
      });
      expect(retrieved.key).toBe(t.key);
      await expect(
        client.tasks.retrieve({ key: t.key, internal: true }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should retrieve a task by its name", async () => {
      const name = `test-${id.create()}`;
      const m = await testRack.createTask({
        name,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const retrieved = await client.tasks.retrieve({ name });
      expect(retrieved.key).toBe(m.key);
    });

    it("should reject a name that tasks of two projects share", async () => {
      const name = `test-${id.create()}`;
      const projects = await client.projects.create([
        { name: `stand_3 ${id.create()}` },
        { name: `stand_4 ${id.create()}` },
      ]);
      await Promise.all(
        projects.map((p) =>
          testRack.createTask({
            name,
            config: { routingKey: ROUTING_KEY },
            type: "pagerduty_alert",
            project: p.key,
          }),
        ),
      );
      await expect(client.tasks.retrieve({ name })).rejects.toThrow(MultipleFoundError);
    });

    it("should name the operator at fault in a where tree", async () => {
      await expect(
        // @ts-expect-error - a name operator takes a string.
        client.tasks.retrieve({ where: { name: { eq: 5 } } }),
      ).rejects.toThrow(/at where\.name\n.*\n\s*✗ "eq": 5 {2}× expected string/);
    });

    it("should name the filter field at fault", async () => {
      await expect(
        // @ts-expect-error - internal takes a boolean.
        client.tasks.retrieve({ internal: "yes" }),
      ).rejects.toThrow('✗ "internal": "yes"  × expected boolean');
    });

    it("should retrieve tasks by search term", async () => {
      const prefix = `searchable-task-${id.create()}`;
      const names = [`${prefix}-1`, `${prefix}-2`];
      await Promise.all(
        names.map((name) =>
          testRack.createTask({ name, config: {}, type: "pagerduty_alert" }),
        ),
      );
      const results = await client.tasks.retrieve({ searchTerm: prefix });
      expect(results.map((t) => t.name).sort()).toEqual(names);
    });

    describe("status", () => {
      it("should include task status when requested", async () => {
        const t = await testRack.createTask({
          name: `test ${id.create()}`,
          config: { routingKey: ROUTING_KEY },
          type: "pagerduty_alert",
        });
        const communicatedStatus = createStoppedStatus(t, testRack.key);
        await client.statuses.set(communicatedStatus);
        await expect
          .poll(async () => {
            const retrieved = await client.tasks.retrieve({
              key: t.key,
              includeStatus: true,
            });
            return retrieved.status?.variant === communicatedStatus.variant;
          })
          .toBe(true);
      });
    });

    describe("request object format", () => {
      const testTasks: Array<{ key: string; name: string; type: string }> = [];
      let secondRack: any;

      beforeAll(async () => {
        secondRack = await client.racks.create({ name: "test-rack-2" });

        const taskConfigs = [
          { name: "sensor_task1", type: "pagerduty_alert", rack: testRack },
          { name: "sensor_task2", type: "pagerduty_alert", rack: testRack },
          { name: "actuator_task1", type: "labjack_scan", rack: testRack },
          { name: "actuator_task2", type: "labjack_scan", rack: secondRack },
          { name: "controller_task", type: "opc_scan", rack: secondRack },
        ];

        for (const config of taskConfigs) {
          const task = await config.rack.createTask({
            name: config.name,
            type: config.type,
            config: {},
          });
          testTasks.push({ key: task.key, name: config.name, type: config.type });
        }
      });

      it("should retrieve tasks by rack", async () => {
        const result = await client.tasks.retrieve({ rack: testRack.key });
        expect(result.length).toBeGreaterThanOrEqual(3);
        expect(result.every((t) => t.rack === testRack.key)).toBe(true);
      });

      it("should retrieve tasks by multiple keys", async () => {
        const keysToQuery = testTasks.slice(0, 2).map((t) => t.key);
        const result = await client.tasks.retrieve({ key: keysToQuery });
        expect(result).toHaveLength(2);
        expect(result.map((t) => t.key).sort()).toEqual(keysToQuery.sort());
      });

      it("should retrieve tasks by multiple names", async () => {
        const namesToQuery = ["sensor_task1", "actuator_task1"];
        const result = await client.tasks.retrieve({ name: namesToQuery });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(result.every((t) => namesToQuery.includes(t.name))).toBe(true);
      });

      it("should retrieve tasks by types", async () => {
        const result = await client.tasks.retrieve({ type: ["pagerduty_alert"] });
        expect(result.length).toBeGreaterThanOrEqual(2);
        expect(result.every((t) => t.type === "pagerduty_alert")).toBe(true);
      });

      it("should retrieve tasks by multiple types", async () => {
        const typesToQuery = ["pagerduty_alert", "labjack_scan"];
        const result = await client.tasks.retrieve({ type: typesToQuery });
        expect(result.length).toBeGreaterThanOrEqual(4);
        expect(result.every((t) => typesToQuery.includes(t.type))).toBe(true);
      });

      it("should page with a limit and a cursor", async () => {
        const firstPage = await client.tasks.retrieve({
          rack: testRack.key,
          limit: 2,
        });
        expect(firstPage.length).toBeLessThanOrEqual(2);

        if (firstPage.length === 2) {
          const secondPage = await client.tasks.retrieve({
            rack: testRack.key,
            limit: 2,
            after: { key: firstPage[1].key },
          });

          const firstPageKeys = firstPage.map((t) => t.key);
          const secondPageKeys = secondPage.map((t) => t.key);
          expect(firstPageKeys.every((key) => !secondPageKeys.includes(key))).toBe(
            true,
          );
        }
      });

      it("should support combined filters", async () => {
        const result = await client.tasks.retrieve({
          rack: testRack.key,
          type: ["pagerduty_alert"],
          includeStatus: true,
        });
        expect(result.length).toBeGreaterThanOrEqual(1);
        expect(result.every((t) => t.type === "pagerduty_alert")).toBe(true);

        await expect
          .poll(async () => {
            const tasks = await client.tasks.retrieve({
              rack: testRack.key,
              type: ["pagerduty_alert"],
              includeStatus: true,
            });
            return tasks.every((t) => t.status !== undefined);
          })
          .toBe(true);
      });

      it("should handle empty results gracefully", async () => {
        const result = await client.tasks.retrieve({ type: ["nonexistent_type"] });
        expect(result).toEqual([]);
      });

      it("should combine rack and type filters", async () => {
        const result = await client.tasks.retrieve({
          rack: secondRack.key,
          type: ["labjack_scan"],
        });
        expect(result.length).toBeGreaterThanOrEqual(1);
        expect(result.every((t) => t.type === "labjack_scan")).toBe(true);
      });

      it("should combine rack and type in a flat filter", async () => {
        const result = await client.tasks.retrieve({
          rack: secondRack.key,
          type: ["labjack_scan"],
        });
        expect(result.length).toBeGreaterThanOrEqual(1);
        expect(result.every((t) => t.type === "labjack_scan")).toBe(true);
      });

      it("should handle a limit", async () => {
        const result = await client.tasks.retrieve({
          limit: 1,
        });
        expect(result).toHaveLength(1);
      });

      it("should retrieve tasks with includeStatus in request object", async () => {
        const result = await client.tasks.retrieve({
          rack: testRack.key,
          includeStatus: true,
        });
        expect(result.length).toBeGreaterThanOrEqual(1);

        await expect
          .poll(async () => {
            const tasks = await client.tasks.retrieve({
              rack: testRack.key,
              includeStatus: true,
            });
            return tasks.every((t) => t.status !== undefined);
          })
          .toBe(true);
      });
    });
  });

  describe("dispatch", () => {
    const routingKey = (value: string) =>
      task.set({ path: ["config", "routingKey"], value });

    it("should store the actions and settle the cached task on the echo", async () => {
      await waitForStreamLive(client.connection);
      const t = await testRack.createTask({
        name: `dispatch-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(await client.tasks.dispatch(t.key, routingKey(OTHER_ROUTING_KEY))).toBe(
        true,
      );
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.config).toMatchObject({ routingKey: OTHER_ROUTING_KEY });
      expect(stored.configHash).not.toBe(t.configHash);
      await client.tasks.settled(t.key);
      const cached = await client.tasks.retrieve(t.key);
      expect(cached.config).toEqual(stored.config);
      expect(cached.configHash).toBe(stored.configHash);
    });

    it("should apply list actions to the config", async () => {
      const t = await testRack.createTask({
        name: `dispatch-list-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      await client.tasks.dispatch(t.key, [
        task.insert({
          path: ["config", "alerts"],
          value: { key: "a", status: "st-a", errors_critical: true },
        }),
        task.insert({
          path: ["config", "alerts"],
          value: { key: "b", status: "st-b" },
        }),
        task.move({ path: ["config", "alerts"], key: "b" }),
      ]);
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.config.alerts).toEqual([
        expect.objectContaining({ key: "b", status: "st-b" }),
        expect.objectContaining({
          key: "a",
          status: "st-a",
          errorsCritical: true,
        }),
      ]);
    });

    it("should throw without a send when the task is not cached", async () => {
      const t = await testRack.createTask({
        name: `dispatch-uncached-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const fresh = createTestClient();
      const send = spyOnSend(fresh);
      await expect(
        fresh.tasks.dispatch(t.key, routingKey(OTHER_ROUTING_KEY)),
      ).rejects.toThrow(NotCachedError);
      expect(requestsTo(send, "/task/dispatch")).toEqual([]);
    });

    it("should adopt the config the Core stores when it fills a default", async () => {
      await waitForStreamLive(client.connection);
      const a = await client.arcs.create({
        name: `dispatch-${id.create()}`,
        type: "automation",
        source: { mode: "text" },
      });
      const t = await testRack.createTask({
        name: `dispatch-default-${id.create()}`,
        config: { arcKey: a.key, performance: "high" },
        type: "arc",
      });
      expect(
        await client.tasks.dispatch(
          t.key,
          task.remove({ path: ["config"], key: "performance" }),
        ),
      ).toBe(true);
      await client.tasks.settled(t.key);
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.config).toMatchObject({ performance: "auto" });
      const cached = await client.tasks.retrieve(t.key);
      expect(cached.config).toEqual(stored.config);
      expect(cached.configHash).toBe(stored.configHash);
    });

    it("should drop actions the Core refuses from the cached task", async () => {
      const t = await testRack.createTask({
        name: `dispatch-refused-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      await expect(
        client.tasks.dispatch(t.key, task.set({ path: ["type"], value: "arc" })),
      ).rejects.toThrow("[type]: the path names no editable field");
      const cached = await client.tasks.retrieve(t.key);
      expect(cached.type).toBe("pagerduty_alert");
      await client.tasks.settled(t.key);
    });
  });

  describe("references", () => {
    it("should clear a deleted status from the cached task's alerts", async () => {
      await waitForStreamLive(client.connection);
      const st = await client.statuses.set({
        key: uuid.create(),
        name: "detached",
        variant: "info",
        message: "detached",
      });
      const t = await testRack.createTask({
        name: `detach-${id.create()}`,
        config: { routingKey: ROUTING_KEY, alerts: [{ key: "a", status: st.key }] },
        type: "pagerduty_alert",
      });
      await client.statuses.delete(st.key);
      const stored = await createTestClient().tasks.retrieve(t.key);
      expect(stored.config.alerts).toEqual([
        expect.objectContaining({ key: "a", status: "" }),
      ]);
      expect(stored.configHash).not.toBe(t.configHash);
      await expect
        .poll(() => expectLive(client.tasks.watch(t.key).getCached()).configHash)
        .toBe(stored.configHash);
      expect(expectLive(client.tasks.watch(t.key).getCached()).config).toEqual(
        stored.config,
      );
    });
  });

  describe("lifecycle methods", () => {
    it("should start a task", async () => {
      const t = await testRack.createTask({
        name: `lifecycle-start-test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      await t.start();
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ task: t.key, type: "start" });
      streamer.close();
    });

    it("should stop a task", async () => {
      const t = await testRack.createTask({
        name: `lifecycle-stop-test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      await t.stop();
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ task: t.key, type: "stop" });
      streamer.close();
    });

    it("should run a task with automatic start and stop", async () => {
      const t = await testRack.createTask({
        name: `lifecycle-run-test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      let executedCallback = false;

      await t.run(async () => {
        executedCallback = true;
      });

      expect(executedCallback).toBe(true);

      // Should have received both start and stop commands
      const commands: task.Command[] = [];
      await expect
        .poll(async () => {
          try {
            const fr = await streamer.read();
            commands.push(...parseCommands(fr.get(task.COMMAND_CHANNEL_NAME)));

            return (
              commands.some((c) => c.task === t.key && c.type === "start") &&
              commands.some((c) => c.task === t.key && c.type === "stop")
            );
          } catch {
            return false;
          }
        })
        .toBe(true);

      streamer.close();
    });

    it("should stop task even if callback throws error", async () => {
      const t = await testRack.createTask({
        name: `lifecycle-run-error-test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);

      await expect(
        t.run(async () => {
          throw new Error("Test error");
        }),
      ).rejects.toThrow("Test error");

      // Should still have received stop command
      const stopCommands: task.Command[] = [];
      await expect
        .poll(async () => {
          try {
            const fr = await streamer.read();
            const cmds = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
            for (const cmd of cmds)
              if (cmd.task === t.key && cmd.type === "stop") stopCommands.push(cmd);

            return stopCommands.length > 0;
          } catch {
            return false;
          }
        })
        .toBe(true);

      streamer.close();
    });
  });

  describe("executeCommand", () => {
    it("should execute a command on a task", async () => {
      const type = "testCmd";
      const args = { a: "dog" };
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      const key = await client.tasks.executeCommand({
        task: t.key,
        type,
        args,
      });
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ key, task: t.key, type, args });
      streamer.close();
    });
    it("should send every key in snake_case", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      const key = await client.tasks.executeCommand({
        task: t.key,
        type: "testCmd",
        args: { serverConnection: { nodeId: "a" } },
        configHash: "seen",
      });
      const readCommand = async (): Promise<unknown> => {
        while (true) {
          const fr = await streamer.read();
          const samples = Array.from(
            fr.get(task.COMMAND_CHANNEL_NAME) as Iterable<unknown>,
          );
          const sample = samples.find((s) => (s as { key: string }).key === key);
          if (sample != null) return sample;
        }
      };
      expect(await readCommand()).toEqual({
        key,
        task: t.key,
        type: "testCmd",
        args: { server_connection: { node_id: "a" } },
        config_hash: "seen",
        pinned: false,
      });
      streamer.close();
    });
    it("should stamp the config hash from the task instance", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      expect(t.configHash).not.toEqual("");
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      const key = await t.executeCommand({ type: "start" });
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ key, task: t.key, configHash: t.configHash });
      streamer.close();
    });
    it("should stamp the config hash from the cached task row", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      await client.tasks.retrieve(t.key);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      const key = await client.tasks.executeCommand({ task: t.key, type: "start" });
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ key, task: t.key, configHash: t.configHash });
      streamer.close();
    });
    it("should send a pinned start with the given hash", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      const key = await client.tasks.executeCommand({
        task: t.key,
        type: "start",
        configHash: "seen",
        pinned: true,
      });
      await expect
        .poll<Promise<task.Command>>(async () => {
          const fr = await streamer.read();
          const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
          return commands[commands.length - 1];
        })
        .toMatchObject({ key, task: t.key, configHash: "seen", pinned: true });
      streamer.close();
    });
    it("should release the command channel when the write fails", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const cmd = await client.channels.retrieve(task.COMMAND_CHANNEL_NAME);
      // Cyclic args fail to encode after the writer opens.
      const args: Record<string, unknown> = {};
      args.self = args;
      await expect(t.executeCommand({ type: "start", args })).rejects.toThrow(
        RangeError,
      );
      const w = await client.openWriter({
        channels: [cmd.key],
        controlSubject: { name: "holder" },
      });
      try {
        await expect
          .poll(async () => (await client.control.retrieve(cmd.key)).subject)
          .toMatchObject({ key: w.subjectKey, name: "holder" });
      } finally {
        await w.close();
      }
    });
    it("should timeout on a synchronously executed command", async () => {
      const r = await createRunningRack(client);
      const t = await r.createTask({
        name: `test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      await expect(
        t.executeCommandSync({ type: "test", timeout: TimeSpan.milliseconds(1) }),
      ).rejects.toThrow(new Error(`Command to ${t.name} timed out after 1ms`));
    });
    it("should name the task by key when its name lookup fails", async () => {
      const t = await testRack.createTask({
        name: `test ${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      await client.tasks.delete(t.key);
      const err = await client.tasks
        .executeCommandSync({
          task: t.key,
          type: "test",
          timeout: TimeSpan.milliseconds(1),
          statusDataZ: z.unknown(),
        })
        .catch((e: unknown) => e);
      expect(err).toEqual(
        new Error(`Command to task with key ${t.key} timed out after 1ms`),
      );
      expect(err).toHaveProperty("cause", expect.any(Error));
    });
  });

  describe("with schemas", () => {
    const schemas = {
      type: z.literal("pagerduty_alert"),
      config: z.object({
        routingKey: z.string(),
        autoStart: z.boolean(),
        alerts: z.array(z.object({ key: z.string(), status: z.string() })),
      }),
      statusData: z.unknown().optional(),
    };

    it("should create and retrieve a task with typed config", async () => {
      const config = {
        routingKey: ROUTING_KEY,
        autoStart: true,
        alerts: [{ key: "a1", status: "st1" }],
      };
      const t = await testRack.createTask(
        {
          name: `typed-config-task ${id.create()}`,
          type: "pagerduty_alert",
          config,
        },
        schemas,
      );
      expect(t.config.routingKey).toBe(ROUTING_KEY);
      expect(t.config.autoStart).toBe(true);

      const retrieved = await client.tasks.retrieve({
        key: t.key,
        schemas,
      });
      expect(retrieved.config.routingKey).toBe(ROUTING_KEY);
      expect(retrieved.config.alerts).toMatchObject([{ key: "a1", status: "st1" }]);
      expect(retrieved.type).toBe("pagerduty_alert");
    });

    it("should retrieve multiple tasks with schemas", async () => {
      const t1 = await testRack.createTask(
        {
          name: `multi-schema-1 ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: ROUTING_KEY, autoStart: false, alerts: [] },
        },
        schemas,
      );
      const t2 = await testRack.createTask(
        {
          name: `multi-schema-2 ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: OTHER_ROUTING_KEY, autoStart: false, alerts: [] },
        },
        schemas,
      );

      const retrieved = await client.tasks.retrieve({ key: [t1.key, t2.key], schemas });
      expect(retrieved).toHaveLength(2);
      expect(retrieved[0].config.routingKey).toBe(ROUTING_KEY);
      expect(retrieved[1].config.routingKey).toBe(OTHER_ROUTING_KEY);
    });

    it("should retrieve task by name with schemas", async () => {
      const uniqueName = `schema-name-test-${id.create()}`;
      await testRack.createTask(
        {
          name: uniqueName,
          type: "pagerduty_alert",
          config: { routingKey: ROUTING_KEY, autoStart: false, alerts: [] },
        },
        schemas,
      );

      const retrieved = await client.tasks.retrieve({
        name: uniqueName,
        schemas,
      });
      expect(retrieved.name).toBe(uniqueName);
      expect(retrieved.config.routingKey).toBe(ROUTING_KEY);
    });

    it("should return one task for a filter that sets one", async () => {
      const prefix = `one-option-${id.create()}`;
      await testRack.createTask(
        {
          name: `${prefix}-a`,
          type: "pagerduty_alert",
          config: { routingKey: ROUTING_KEY, autoStart: false, alerts: [] },
        },
        schemas,
      );
      const retrieved = await client.tasks.retrieve({
        name: { startsWith: prefix },
        one: true,
        schemas,
      });
      expect(retrieved.config.routingKey).toBe(ROUTING_KEY);
    });

    it("should return one task for a plain key beside other fields", async () => {
      const t = await testRack.createTask(
        {
          name: `one-schema ${id.create()}`,
          type: "pagerduty_alert",
          config: { routingKey: OTHER_ROUTING_KEY, autoStart: false, alerts: [] },
        },
        schemas,
      );
      const retrieved = await client.tasks.retrieve({
        key: t.key,
        internal: false,
        schemas,
      });
      expect(retrieved.config.routingKey).toBe(OTHER_ROUTING_KEY);
      await expect(
        client.tasks.retrieve({ key: t.key, internal: true, schemas }),
      ).rejects.toThrow(NotFoundError);
    });

    it("should reject a malformed key with or without schemas", async () => {
      const schemas = {
        type: z.literal("ni"),
        config: z.object({}),
        statusData: z.unknown(),
      };
      const err = new ValidationError(
        "task params address a single key but do not match the single-query " +
          "schema.\nFailed to parse task single query params (1 issue)\n\n  {\n" +
          '  ✗ "key": "not-a-uuid"  × expected uuid format\n  }',
      );
      await expect(client.tasks.retrieve({ key: "not-a-uuid" })).rejects.toThrow(err);
      await expect(
        client.tasks.retrieve({ key: "not-a-uuid", schemas }),
      ).rejects.toThrow(err);
    });

    it("should retrieve one task by type and rack when one is set", async () => {
      const schemas = {
        type: z.literal("modbus_scan"),
        config: z.object({ rate: z.number() }),
        statusData: z.unknown(),
      };
      const r = await client.racks.create({ name: "type-status" });
      const created = await r.createTask(
        {
          name: `type-status ${id.create()}`,
          type: "modbus_scan",
          config: { rate: 1 },
        },
        schemas,
      );
      const retrieved = await client.tasks.retrieve({
        type: "modbus_scan",
        rack: r.key,
        includeStatus: true,
        one: true,
        schemas,
      });
      expect(retrieved.key).toBe(created.key);
    });

    it("should retrieve the tasks of a type and rack as a list", async () => {
      const customSchemas = {
        type: z.literal("modbus_scan"),
        config: z.object({ rate: z.number() }),
        statusData: z.unknown(),
      };
      const r = await client.racks.create({ name: "type-list" });
      const created = await client.tasks.create(
        [42, 43].map((rate) => ({
          name: `type-list-${rate} ${id.create()}`,
          type: "modbus_scan" as const,
          rack: r.key,
          config: { rate },
        })),
        customSchemas,
      );
      const params = { type: "modbus_scan", rack: r.key };
      const typed = await client.tasks.retrieve({ ...params, schemas: customSchemas });
      expect(typed.map((t) => t.config.rate).sort()).toEqual([42, 43]);
      const cached = await client.tasks.retrieve(params);
      expect(cached.map((t) => t.key).sort()).toEqual(created.map((t) => t.key).sort());
    });
  });

  const stopHeartbeat = new Map<rack.Key, () => Promise<void>>();

  // The change stream can deliver a status written before the wait began, so each
  // rack starts with the status of a running Driver. The Core takes a rack with no
  // status for 5 s as down, so the rack reports each second until its spec ends or
  // takes it down.
  const createRunningRack = async (c: Synnax): Promise<rack.Rack> => {
    const running = {
      variant: "success",
      message: "Driver running",
      details: { running: true },
    } as const;
    const r = await c.racks.create({
      name: `running-${id.create()}`,
      status: running,
    });
    const stopped = Promise.withResolvers<void>();
    let beating = true;
    let failure: Error | null = null;
    const heartbeat = (async () => {
      while (true) {
        await Promise.race([sleep.sleep(TimeSpan.seconds(1)), stopped.promise]);
        if (!beating) return;
        // A failed beat fails the spec when it ends, and the rack keeps beating.
        await writer.statuses
          .set({
            ...running,
            owner: rack.resourceID(r.key),
            name: "Rack Status",
            time: TimeStamp.now(),
          })
          .catch((e: unknown) => {
            failure ??= errors.fromUnknown(e);
          });
      }
    })();
    const stop = async () => {
      beating = false;
      stopped.resolve();
      await heartbeat;
      if (failure != null) throw failure;
    };
    stopHeartbeat.set(r.key, stop);
    onTestFinished(stop);
    return r;
  };

  // A rack with no Driver goes down within seconds of its creation, and the client
  // reads that state, so tests that need one state or the other must say which.
  const setRackStatus = async (
    key: number,
    variant: status.Variant,
    message: string,
    running: boolean = variant === "success",
  ) => {
    await client.statuses.set({
      owner: rack.resourceID(key),
      name: "Rack Status",
      variant,
      message,
      time: TimeStamp.now(),
      details: { running },
    });
  };

  // A task's creation placeholder echoes back over the status stream at its own pace.
  // Statuses stream in write order, so once a later write by another client lands here,
  // the echo cannot overwrite a status the spec sets after this returns. A heartbeat
  // can replace the write in the cache before a read, so this waits for its set.
  const setRackAliveAfterEcho = async (key: rack.Key) => {
    await waitForStreamLive(client.connection);
    const message = `alive-${id.create()}`;
    const { promise: landed, resolve: land } = Promise.withResolvers<void>();
    const off = client.statuses.onSet((s) => {
      if (s.message === message) land();
    });
    try {
      await writer.statuses.set({
        owner: rack.resourceID(key),
        name: "Rack Status",
        variant: "success",
        message,
        time: TimeStamp.now(),
        details: { running: true },
      });
      await landed;
    } finally {
      off();
    }
  };

  // A Driver writes its statuses to the Core. A status set only in the local store
  // would lose to any refetch, which returns the Core's stored status.
  const writeAndSee = async (stat: task.Status) => {
    await writer.statuses.set(stat);
    await expect
      .poll(() => client.statuses.store.get(stat.key)?.message)
      .toBe(stat.message);
  };

  const createAlert = async (r: rack.Rack, name: string) => {
    const t = await r.createTask({
      name: `${name}-${id.create()}`,
      config: {},
      type: "pagerduty_alert",
    });
    return { t, key: statusKeyOf(task.resourceID(t.key)) };
  };

  const watchLoading = (key: status.Key) => {
    const { promise: loading, resolve } = Promise.withResolvers<void>();
    const off = client.statuses.store.subscribe((event) => {
      if (event.variant === "set" && event.value.variant === "loading") resolve();
    }, key);
    return { loading, off };
  };

  const fakeTimeouts = () =>
    vi.useFakeTimers({
      toFake: ["setTimeout", "clearTimeout"],
      shouldAdvanceTime: true,
    });

  // The status a Driver writes for a task. Only a success marks the task as running.
  const createTaskStatus = (
    t: task.Task,
    variant: status.Variant,
    message: string,
    cmd: string = "",
    time: TimeStamp = TimeStamp.now(),
  ): task.Status => ({
    key: statusKeyOf(task.resourceID(t.key)),
    owner: task.resourceID(t.key),
    labels: [],
    name: "Task Status",
    variant,
    message,
    description: "",
    time,
    details: {
      running: variant === "success",
      cmd,
      configHash: "",
      rack: t.rack,
      data: {},
    },
  });

  describe("executeCommandSync", () => {
    // The wait reads statuses before it sends the command, so once the command lands,
    // the wait sees every status written after it.
    const readCommand = async (
      streamer: framer.Streamer,
      key: task.Key,
    ): Promise<task.Command> => {
      while (true) {
        const fr = await streamer.read();
        const commands = parseCommands(fr.get(task.COMMAND_CHANNEL_NAME));
        const cmd = commands.find((c) => c.task === key);
        if (cmd != null) return cmd;
      }
    };

    const setDriverNotRunning = async (key: rack.Key) => {
      await stopHeartbeat.get(key)?.();
      await writer.statuses.set({
        owner: rack.resourceID(key),
        name: "Rack Status",
        variant: "warning",
        message: "Driver not running",
        description: "The Core has not heard from the Driver.",
        time: TimeStamp.now(),
        details: { running: false },
      });
    };

    it("should keep waiting through an error of a Driver that still runs", async () => {
      const failing = await createRunningRack(client);
      const { t } = await createAlert(failing, "failing");
      const streamer = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const wait = t.executeCommandSync({ type: "scan", timeout: TimeSpan.minutes(1) });
      const { key } = await readCommand(streamer, t.key);
      await writer.statuses.set({
        owner: rack.resourceID(failing.key),
        name: "Rack Status",
        variant: "error",
        message: "Failed to open outbox",
        time: TimeStamp.now(),
        details: { running: true },
      });
      await writer.statuses.set(createTaskStatus(t, "success", "Scanned", key));
      expect(await wait).toMatchObject({ message: "Scanned" });
    });

    it("should return no replies for an empty batch", async () => {
      const wait = client.tasks.executeCommandSync({
        commands: [],
        timeout: TimeSpan.milliseconds(100),
        statusDataZ: z.unknown(),
      });
      const ended = await Promise.race([
        wait,
        sleep.sleep(TimeSpan.seconds(1)).then(() => "waiting"),
      ]);
      expect(ended).toEqual([]);
    });

    it("should take the answer of a disabled task as the reply", async () => {
      const alive = await createRunningRack(client);
      const { t } = await createAlert(alive, "disabled");
      const streamer = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const wait = t.executeCommandSync({ type: "start" });
      const { key } = await readCommand(streamer, t.key);
      await writer.statuses.set(
        createTaskStatus(t, "disabled", "Scanner disabled", key),
      );
      expect(await wait).toMatchObject({
        variant: "disabled",
        message: "Scanner disabled",
        details: { cmd: key, running: false },
      });
    });

    describe.each([
      ["tare", async (t: task.Task, keys?: channel.Key[]) => await t.tare(keys)],
      [
        "clear_tare",
        async (t: task.Task, keys?: channel.Key[]) => await t.clearTare(keys),
      ],
    ] as const)("%s", (type, send) => {
      it.each([[undefined], [[1048577, 1048578]]])(
        "should send the channels %j and wait for the Driver",
        async (keys) => {
          const { t } = await createAlert(await createRunningRack(client), type);
          const streamer = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => streamer.close());
          const wait = send(t, keys);
          const cmd = await readCommand(streamer, t.key);
          expect(cmd).toMatchObject({ type, args: { keys: keys ?? [] } });
          await writer.statuses.set(createTaskStatus(t, "success", "Tared", cmd.key));
          await expect(wait).resolves.toBeUndefined();
        },
      );

      it("should throw the error of the Driver", async () => {
        const { t } = await createAlert(await createRunningRack(client), type);
        const streamer = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => streamer.close());
        const refused = expect(send(t)).rejects.toMatchObject({
          message: "Failed to tare",
          description: "The task is not running.",
        });
        const { key } = await readCommand(streamer, t.key);
        await writer.statuses.set({
          ...createTaskStatus(t, "error", "Failed to tare", key),
          description: "The task is not running.",
        });
        await refused;
      });
    });

    it("should end the wait when the Driver of the task goes down", async () => {
      const dying = await createRunningRack(client);
      const t = await dying.createTask({
        name: `dying-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const wait = t.executeCommandSync({ type: "scan", timeout: TimeSpan.minutes(1) });
      // Handled before the outage, which can reject the wait before its write returns.
      const ended = expect(wait).rejects.toMatchObject({
        message: "Driver not running",
        description: "The Core has not heard from the Driver.",
      });
      await readCommand(streamer, t.key);
      await setDriverNotRunning(dying.key);
      await ended;
    });

    it("should end the wait of a command sent through the client", async () => {
      const dying = await createRunningRack(client);
      const t = await dying.createTask({
        name: `dying-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const wait = client.tasks.executeCommandSync({
        commands: [{ task: t.key, type: "scan" }],
        timeout: TimeSpan.minutes(1),
        statusDataZ: z.unknown(),
      });
      const ended = expect(wait).rejects.toThrow("Driver not running");
      await readCommand(streamer, t.key);
      await setDriverNotRunning(dying.key);
      await ended;
    });

    it("should end the wait of a batch that holds a deleted task", async () => {
      const dying = await createRunningRack(client);
      const live = await dying.createTask({
        name: `live-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const gone = await testRack.createTask({
        name: `gone-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      await client.tasks.delete(gone.key);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const wait = client.tasks.executeCommandSync({
        commands: [
          { task: gone.key, type: "scan" },
          { task: live.key, type: "scan" },
        ],
        timeout: TimeSpan.minutes(1),
        statusDataZ: z.unknown(),
      });
      const ended = expect(wait).rejects.toThrow("Driver not running");
      await readCommand(streamer, live.key);
      await setDriverNotRunning(dying.key);
      await ended;
    });

    it.each(["success", "warning"] as const)(
      "should keep waiting through a %s status from a running Driver",
      async (variant) => {
        const alive = await createRunningRack(client);
        const t = await alive.createTask({
          name: `alive-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => streamer.close());
        const wait = t.executeCommandSync({
          type: "scan",
          timeout: TimeSpan.minutes(1),
        });
        const cmd = await readCommand(streamer, t.key);
        await writer.statuses.set({
          owner: rack.resourceID(alive.key),
          name: "Rack Status",
          variant,
          message: "Driver is running",
          time: TimeStamp.now(),
          details: { running: true },
        });
        const reply = {
          owner: task.resourceID(t.key),
          name: t.name,
          variant: "success" as const,
          message: "Scan complete",
          description: "",
          time: TimeStamp.now(),
          details: {
            running: true,
            cmd: cmd.key,
            configHash: "",
            rack: alive.key,
            data: {},
          },
        };
        await writer.statuses.set(reply);
        expect(await wait).toMatchObject({ message: "Scan complete" });
      },
    );

    const setReply = async (
      t: task.Task,
      cmd: task.Command,
      variant: "loading" | "success",
      message: string,
    ): Promise<void> => {
      await writer.statuses.set({
        owner: task.resourceID(t.key),
        name: t.name,
        variant,
        message,
        description: "",
        time: TimeStamp.now(),
        details: {
          running: variant === "success",
          cmd: cmd.key,
          configHash: "",
          rack: t.rack,
          data: {},
        },
      });
    };

    it("should wait past the timeout for the final status after a loading reply", async () => {
      const r = await createRunningRack(client);
      const t = await r.createTask({
        name: `slow-start-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const timeout = TimeSpan.milliseconds(500);
      const wait = t.executeCommandSync({ type: "start", timeout });
      const cmd = await readCommand(streamer, t.key);
      await setReply(t, cmd, "loading", "Starting task");
      await sleep.sleep(timeout.mult(2));
      await setReply(t, cmd, "success", "Started task");
      expect(await wait).toMatchObject({ variant: "success", message: "Started task" });
    });

    it("should give up two minutes after a loading reply with no final status", async () => {
      const r = await createRunningRack(client);
      const t = await r.createTask({
        name: `lost-start-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const timers = createManualTimer();
      const wait = t.executeCommandSync({
        type: "start",
        timeout: TimeSpan.minutes(1),
        timer: timers.start,
      });
      const cmd = await readCommand(streamer, t.key);
      // The write timer starts only when the write ends before the first reply.
      await timers.started(0);
      await setReply(t, cmd, "loading", "Starting task");
      const final = await timers.started(1);
      expect(final.span).toEqual(TimeSpan.minutes(2));
      final.expire();
      await expect(wait).rejects.toThrow(
        new Error(`Command to ${t.name} timed out after ${final.span.toString()}`),
      );
    });

    it("should return the reply of each command in a batch to one task", async () => {
      const r = await createRunningRack(client);
      const t = await r.createTask({
        name: `batch-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const timers = createManualTimer();
      const wait = client.tasks.executeCommandSync({
        commands: [
          { task: t.key, type: "scan" },
          { task: t.key, type: "tare" },
        ],
        timeout: TimeSpan.minutes(1),
        timer: timers.start,
        statusDataZ: z.unknown(),
      });
      const fr = await streamer.read();
      const [scan, tare] = fr.get(task.COMMAND_CHANNEL_NAME).parseJSON(task.commandZ);
      // The wait for the write starts only when no reply has ended it.
      await timers.started(0);
      await setReply(t, tare, "success", "Tared");
      await setReply(t, scan, "success", "Scanned");
      // Expires the wait for the final statuses, which both replies have ended.
      (await timers.started(1)).expire();
      expect(await wait).toMatchObject([{ message: "Scanned" }, { message: "Tared" }]);
    });

    it("should restart the wait for the final status on each loading reply", async () => {
      const r = await createRunningRack(client);
      const t = await r.createTask({
        name: `long-start-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      const timers = createManualTimer();
      const wait = t.executeCommandSync({
        type: "start",
        timeout: TimeSpan.minutes(1),
        timer: timers.start,
      });
      const cmd = await readCommand(streamer, t.key);
      await timers.started(0);
      await setReply(t, cmd, "loading", "Starting task");
      const first = await timers.started(1);
      await setReply(t, cmd, "loading", "Still starting task");
      await timers.started(2);
      first.expire();
      await setReply(t, cmd, "success", "Started task");
      expect(await wait).toMatchObject({ variant: "success", message: "Started task" });
    });

    describe.each([
      { replies: "the change stream", cache: true, streamers: 0 },
      { replies: "a streamer of its own", cache: false, streamers: 1 },
    ])("with the replies on $replies", ({ cache, streamers }) => {
      const sender = createTestClient({ cache });

      beforeAll(async () => {
        await sender.connect();
        if (cache) await waitForStreamLive(sender.connection);
      });

      const createWait = async (timeout: TimeSpan = TimeSpan.minutes(1)) => {
        const r = await createRunningRack(sender);
        const t = await r.createTask({
          name: `replies-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => commands.close());
        const openStreamer = vi.spyOn(sender, "openStreamer");
        onTestFinished(() => openStreamer.mockRestore());
        const wait = t.executeCommandSync({ type: "scan", timeout });
        return { rack: r, task: t, commands, openStreamer, wait };
      };

      it("should return the reply of the task", async () => {
        const { task: t, commands, openStreamer, wait } = await createWait();
        const cmd = await readCommand(commands, t.key);
        await setReply(t, cmd, "success", "Scan complete");
        expect(await wait).toMatchObject({ message: "Scan complete" });
        expect(openStreamer).toHaveBeenCalledTimes(streamers);
      });

      it("should end the wait with the error of a Driver that goes down", async () => {
        const { rack: r, task: t, commands, wait } = await createWait();
        const ended = expect(wait).rejects.toMatchObject({
          message: "Driver not running",
          description: "The Core has not heard from the Driver.",
        });
        await readCommand(commands, t.key);
        await setDriverNotRunning(r.key);
        await ended;
      });

      const setRack = async (key: rack.Key, starting: boolean) =>
        await writer.statuses.set({
          owner: rack.resourceID(key),
          name: "Rack Status",
          variant: starting ? "loading" : "success",
          message: starting ? "Driver is starting" : "Driver is running",
          time: TimeStamp.now(),
          details: { running: !starting },
        });

      const createStartingTask = async (c: Synnax = sender) => {
        const r = await c.racks.create({ name: `starting-${id.create()}` });
        const t = await r.createTask({
          name: `starting-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        await setRack(r.key, true);
        if (cache)
          await expect
            .poll(() => c.statuses.ownedBy(rack.resourceID(r.key))?.message)
            .toBe("Driver is starting");
        const openWriter = vi.spyOn(c, "openWriter");
        onTestFinished(() => openWriter.mockRestore());
        return { r, t, openWriter };
      };

      // The test Core has one version, so the client reports another one for it.
      const setCoreVersion = (nodeVersion: string) => {
        const { status: held } = sender.connection;
        if (held.variant === "error") throw held.details.error ?? new Error("offline");
        const spy = vi.spyOn(sender.connection, "status", "get").mockReturnValue({
          ...held,
          details: { ...held.details, nodeVersion, checking: false },
        });
        onTestFinished(() => spy.mockRestore());
      };

      const setDriverVersion = async (key: rack.Key, version: string) =>
        await sender.racks.dispatch(
          key,
          rack.set({ path: ["version"], value: version }),
        );

      const createVersionedTask = async (version?: string) => {
        const r = await createRunningRack(sender);
        if (version != null) await setDriverVersion(r.key, version);
        const t = await r.createTask({
          name: `versions-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        return { r, t };
      };

      // A client with no live cache reads that the Driver is starting before it holds
      // the start, and then opens a streamer.
      const holdStart = async (send: () => Promise<unknown>) => {
        const openStreamer = vi.spyOn(sender, "openStreamer");
        onTestFinished(() => openStreamer.mockRestore());
        const sent = send();
        sent.catch(() => {});
        if (!cache) await expect.poll(() => openStreamer.mock.calls.length).toBe(1);
        return { sent };
      };

      const mismatch = { message: "Driver 0.61.2 cannot work with Core 0.62.0" };

      it("should end the wait on a Driver of another minor", async () => {
        setCoreVersion("0.62.0");
        const { t } = await createVersionedTask("0.61.2");
        await expect(
          t.executeCommandSync({ type: "scan", timeout: TimeSpan.minutes(1) }),
        ).rejects.toMatchObject(mismatch);
      });

      it.each([
        ["of the same minor", "0.62.7"],
        ["of a development build", "0.0.0"],
        ["with no version", undefined],
      ])("should wait on a Driver %s, whatever its status says", async (_, version) => {
        setCoreVersion("0.62.0");
        const { r, t } = await createVersionedTask(version);
        const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => commands.close());
        const send = spyOnSend(sender);
        onTestFinished(() => send.mockRestore());
        const wait = t.executeCommandSync({ type: "scan" });
        const cmd = await readCommand(commands, t.key);
        await writer.statuses.set({
          owner: rack.resourceID(r.key),
          name: "Rack Status",
          variant: "error",
          message: "Driver needs an update",
          time: TimeStamp.now(),
          details: { running: true },
        });
        await setReply(t, cmd, "success", "Scan complete");
        expect(await wait).toMatchObject({ message: "Scan complete" });
        if (cache) expect(requestsTo(send, "/rack/retrieve")).toHaveLength(0);
      });

      it("should fail a command that is no start while the Driver starts", async () => {
        const { t, openWriter } = await createStartingTask();
        await expect(
          t.executeCommandSync({ type: "scan", timeout: TimeSpan.milliseconds(300) }),
        ).rejects.toMatchObject({ message: "Driver is starting" });
        expect(openWriter).not.toHaveBeenCalled();
      });

      const sends = [
        [
          "executeCommand",
          async (_: Synnax, t: task.Task) => await t.executeCommand({ type: "start" }),
        ],
        [
          "executeCommand of the client",
          async (c: Synnax, t: task.Task) =>
            await c.tasks.executeCommand({ task: t.key, type: "start" }),
        ],
        [
          "executeCommandSync",
          async (_: Synnax, t: task.Task) =>
            await t.executeCommandSync({ type: "start" }),
        ],
        [
          "executeCommandSync of the client",
          async (c: Synnax, t: task.Task) =>
            await c.tasks.executeCommandSync({
              task: t.key,
              type: "start",
              statusDataZ: z.unknown(),
            }),
        ],
      ] as const;

      describe.each(sends)("a start from %s while the Driver starts", (name, send) => {
        it("should be sent once, after the Driver runs", async () => {
          const { r, t, openWriter } = await createStartingTask();
          const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => commands.close());
          const wait = send(sender, t);
          await sleep.sleep(TimeSpan.milliseconds(300));
          expect(openWriter).not.toHaveBeenCalled();
          await setRack(r.key, false);
          const cmd = await readCommand(commands, t.key);
          expect(cmd.type).toBe("start");
          if (name.includes("Sync")) await setReply(t, cmd, "success", "Started task");
          await wait;
          expect(openWriter).toHaveBeenCalledOnce();
        });

        it("should fail once a Driver of another minor runs", async () => {
          setCoreVersion("0.62.0");
          const { r, t, openWriter } = await createStartingTask();
          await setDriverVersion(r.key, "0.61.2");
          const { sent } = await holdStart(async () => await send(sender, t));
          const failed = expect(sent).rejects.toMatchObject(mismatch);
          await setRack(r.key, false);
          await failed;
          expect(openWriter).not.toHaveBeenCalled();
        });

        it("should be sent to a Driver that restarts on the minor of the Core", async () => {
          setCoreVersion("0.62.0");
          const { r, t, openWriter } = await createStartingTask();
          await setDriverVersion(r.key, "0.61.2");
          const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => commands.close());
          const { sent } = await holdStart(async () => await send(sender, t));
          await writer.racks.dispatch(
            r.key,
            rack.set({ path: ["version"], value: "0.62.0" }),
          );
          await setRack(r.key, false);
          const cmd = await readCommand(commands, t.key);
          if (name.includes("Sync")) await setReply(t, cmd, "success", "Started task");
          await sent;
          expect(openWriter).toHaveBeenCalledOnce();
        });

        it("should be dropped by a stop", async () => {
          const { r, t } = await createStartingTask();
          const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => commands.close());
          const dropped = expect(send(sender, t)).rejects.toThrow(
            task.StartSupersededError,
          );
          await t.stop();
          await dropped;
          await setRack(r.key, false);
          await t.executeCommand({ type: "scan" });
          expect((await readCommand(commands, t.key)).type).toBe("stop");
          expect((await readCommand(commands, t.key)).type).toBe("scan");
        });

        it("should be dropped by a stop that the starting Driver refuses", async () => {
          const { r, t, openWriter } = await createStartingTask();
          const dropped = expect(send(sender, t)).rejects.toThrow(
            task.StartSupersededError,
          );
          await expect(t.executeCommandSync({ type: "stop" })).rejects.toMatchObject({
            message: "Driver is starting",
          });
          await dropped;
          await setRack(r.key, false);
          expect(openWriter).not.toHaveBeenCalled();
        });

        it("should stay held through a tare that the starting Driver refuses", async () => {
          const { r, t, openWriter } = await createStartingTask();
          const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => commands.close());
          const wait = send(sender, t);
          await expect(t.tare()).rejects.toMatchObject({
            message: "Driver is starting",
          });
          await setRack(r.key, false);
          const cmd = await readCommand(commands, t.key);
          expect(cmd.type).toBe("start");
          if (name.includes("Sync")) await setReply(t, cmd, "success", "Started task");
          await wait;
          expect(openWriter).toHaveBeenCalledOnce();
        });

        it("should be dropped when the client closes", async () => {
          const closing = createTestClient({ cache });
          await closing.connect();
          if (cache) await waitForStreamLive(closing.connection);
          const { t, openWriter } = await createStartingTask(closing);
          const dropped = expect(send(closing, t)).rejects.toThrow(DisconnectedError);
          await closing.close();
          await dropped;
          expect(openWriter).not.toHaveBeenCalled();
        });
      });

      describe.each(sends)("a start from %s that is not sent yet", (_, send) => {
        it("should be dropped by a stop while its writer opens", async () => {
          const r = await createRunningRack(sender);
          const t = await r.createTask({
            name: `opening-${id.create()}`,
            config: {},
            type: "pagerduty_alert",
          });
          const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
          onTestFinished(() => commands.close());
          const opening = Promise.withResolvers<void>();
          const stopped = Promise.withResolvers<void>();
          const openWriter = sender.openWriter.bind(sender);
          const slow = vi
            .spyOn(sender, "openWriter")
            .mockImplementationOnce(async (cfg) => {
              opening.resolve();
              await stopped.promise;
              return await openWriter(cfg);
            });
          onTestFinished(() => slow.mockRestore());
          const dropped = expect(send(sender, t)).rejects.toThrow(
            task.StartSupersededError,
          );
          await opening.promise;
          await t.stop();
          stopped.resolve();
          await dropped;
          await t.executeCommand({ type: "scan" });
          expect((await readCommand(commands, t.key)).type).toBe("stop");
          expect((await readCommand(commands, t.key)).type).toBe("scan");
        });

        // A live cache holds the status of the rack, so only the other client reads it.
        it.skipIf(cache).each([
          { state: "starting", newer: "stop" },
          { state: "starting", newer: "start" },
          { state: "running", newer: "stop" },
          { state: "running", newer: "start" },
        ])(
          "should be dropped by a $newer while it reads the status of a $state Driver",
          async ({ state, newer }) => {
            const { r, t } = await createStartingTask();
            if (state === "running") await setRack(r.key, false);
            const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
            onTestFinished(() => commands.close());
            const reading = Promise.withResolvers<void>();
            const replaced = Promise.withResolvers<void>();
            const retrieve = sender.statuses.retrieveOwned.bind(sender.statuses);
            const slow = vi
              .spyOn(sender.statuses, "retrieveOwned")
              .mockImplementationOnce(async (owners) => {
                const statuses = await retrieve(owners);
                reading.resolve();
                await replaced.promise;
                return statuses;
              });
            onTestFinished(() => slow.mockRestore());
            const dropped = expect(send(sender, t)).rejects.toThrow(
              task.StartSupersededError,
            );
            await reading.promise;
            const next = sender.tasks.executeCommand({ task: t.key, type: newer });
            replaced.resolve();
            await dropped;
            await setRack(r.key, false);
            const key = await next;
            await t.executeCommand({ type: "scan" });
            expect((await readCommand(commands, t.key)).key).toBe(key);
            expect((await readCommand(commands, t.key)).type).toBe("scan");
          },
        );
      });

      it("should fail a start whose Driver does not start in time", async () => {
        const { t, openWriter } = await createStartingTask();
        const began = performance.now();
        await expect(t.start()).rejects.toThrow("Start the task again.");
        expect(performance.now() - began).toBeGreaterThan(4900);
        expect(openWriter).not.toHaveBeenCalled();
      }, 10_000);

      it("should count the hold in the timeout of the caller", async () => {
        const { r, t } = await createStartingTask();
        const timers = createManualTimer();
        const wait = t.executeCommandSync({
          type: "start",
          timeout: TimeSpan.minutes(1),
          timer: timers.start,
        });
        const timedOut = expect(wait).rejects.toThrow("timed out after 1m");
        await sleep.sleep(TimeSpan.milliseconds(300));
        await setRack(r.key, false);
        const left = await timers.started(0);
        expect(left.span.lessThan(TimeSpan.minutes(1))).toBe(true);
        expect(left.span.greaterThan(TimeSpan.seconds(50))).toBe(true);
        left.expire();
        await timedOut;
      });

      it("should send the other commands of a batch at once", async () => {
        const { r, t } = await createStartingTask();
        const other = await (
          await createRunningRack(sender)
        ).createTask({
          name: `other-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => commands.close());
        const wait = sender.tasks.executeCommand({
          commands: [
            { task: t.key, type: "start" },
            { task: other.key, type: "start" },
          ],
        });
        const sent = await readCommand(commands, other.key);
        await setRack(r.key, false);
        const held = await readCommand(commands, t.key);
        expect(await wait).toEqual([held.key, sent.key]);
      });

      it("should start the timeout once the command write ends", async () => {
        const r = await createRunningRack(sender);
        const t = await r.createTask({
          name: `slow-write-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
        const commands = await writer.openStreamer(task.COMMAND_CHANNEL_NAME);
        onTestFinished(() => commands.close());
        const timeout = TimeSpan.milliseconds(300);
        const openWriter = sender.openWriter.bind(sender);
        const slow = vi
          .spyOn(sender, "openWriter")
          .mockImplementationOnce(async (cfg) => {
            await sleep.sleep(timeout.mult(2));
            return await openWriter(cfg);
          });
        onTestFinished(() => slow.mockRestore());
        const wait = t.executeCommandSync({ type: "scan", timeout });
        const cmd = await readCommand(commands, t.key);
        await setReply(t, cmd, "success", "Scan complete");
        expect(await wait).toMatchObject({ message: "Scan complete" });
        expect(slow).toHaveBeenCalledOnce();
      });

      it("should time out when no reply arrives", async () => {
        const { task: t, wait } = await createWait(TimeSpan.milliseconds(200));
        await expect(wait).rejects.toThrow(
          new Error(`Command to ${t.name} timed out after 200ms`),
        );
      });
    });

    it("should end a wait on the change stream with a rack outage written before the command", async () => {
      const sender = createTestClient();
      await sender.connect();
      await waitForStreamLive(sender.connection);
      const r = await createRunningRack(sender);
      const t = await r.createTask({
        name: `outage-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      // Sent before the wait reads statuses, and stored before the command is sent.
      const down = setDriverNotRunning(r.key);
      const openWriter = sender.openWriter.bind(sender);
      const hold = vi
        .spyOn(sender, "openWriter")
        .mockImplementationOnce(async (cfg) => {
          await down;
          return await openWriter(cfg);
        });
      onTestFinished(() => hold.mockRestore());
      await expect(
        t.executeCommandSync({ type: "scan", timeout: TimeSpan.minutes(1) }),
      ).rejects.toMatchObject({
        message: "Driver not running",
        description: "The Core has not heard from the Driver.",
      });
      expect(hold).toHaveBeenCalledOnce();
    });

    it("should not take a stand-in status of the client as the reply", async () => {
      const sender = createTestClient();
      await sender.connect();
      await waitForStreamLive(sender.connection);
      const r = await createRunningRack(sender);
      const t = await r.createTask({
        name: `stand-in-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      await setDriverNotRunning(r.key);
      // A start to a task on a down Driver gets a stand-in warning that names it.
      await expect
        .poll(() => sender.statuses.ownedBy(rack.resourceID(r.key))?.message)
        .toBe("Driver not running");
      await expect(
        t.executeCommandSync({ type: "start", timeout: TimeSpan.milliseconds(300) }),
      ).rejects.toThrow(new Error(`Command to ${t.name} timed out after 300ms`));
    });

    it("should end a wait on the change stream once the stream drops", async () => {
      const { proxy, client: proxied } = await createProxiedTestClient();
      await proxied.connect();
      await waitForStreamLive(proxied.connection);
      const r = await createRunningRack(proxied);
      const t = await r.createTask({
        name: `severed-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      // A sever during the command write fails the write first, so it severs after it.
      const written = Promise.withResolvers<void>();
      const openWriter = proxied.openWriter.bind(proxied);
      const watch = vi
        .spyOn(proxied, "openWriter")
        .mockImplementationOnce(async (cfg) => {
          const w = await openWriter(cfg);
          const close = w.close.bind(w);
          vi.spyOn(w, "close").mockImplementationOnce(async () => {
            await close();
            written.resolve();
          });
          return w;
        });
      onTestFinished(() => watch.mockRestore());
      const wait = t.executeCommandSync({ type: "scan", timeout: TimeSpan.minutes(1) });
      const ended = expect(wait).rejects.toThrow(
        new DisconnectedError("The connection to the Core dropped."),
      );
      await written.promise;
      await proxy.sever();
      await ended;
    });
  });

  describe("onChange", () => {
    it("merges the status a task owns into a subscribed single query", async () => {
      const t = await testRack.createTask({
        name: `status-details-single-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const params = { key: t.key };
      const off = client.tasks.watch(params).onChange(vi.fn());
      try {
        await client.tasks.retrieve(params);
        await client.statuses.set({
          owner: task.resourceID(t.key),
          name: "Task Status",
          variant: "error",
          message: "task failed",
          time: TimeStamp.now(),
          details: { running: false, cmd: "", data: {} },
        });
        await expect
          .poll(() => {
            const cached = client.tasks.watch(params).getCached();
            if (!query.isLive(cached)) return undefined;
            return cached.status?.message;
          })
          .toBe("task failed");
      } finally {
        off();
      }
    });

    it("merges the status a task owns into a subscribed request query", async () => {
      const t = await testRack.createTask({
        name: `status-details-request-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const list = client.tasks.watch({ where: { key: { in: [t.key] } } });
      const off = list.onChange(vi.fn());
      try {
        await list.retrieve();
        await client.statuses.set({
          owner: task.resourceID(t.key),
          name: "Task Status",
          variant: "warning",
          message: "task degraded",
          time: TimeStamp.now(),
          details: { running: true, cmd: "", data: {} },
        });
        await expect
          .poll(() => {
            const records = list.getCached()?.records;
            return records?.find((v) => v.key === t.key)?.status?.message;
          })
          .toBe("task degraded");
      } finally {
        off();
      }
    });

    it("preserves deploy info on the optimistic command-loading status", async () => {
      const t = await testRack.createTask({
        name: `status-loading-carry-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      const params = { key: t.key };
      // The optimistic status is transient: a real one from the cluster replaces it, so
      // it has to be captured as it is delivered rather than read back later.
      const loading: Array<NonNullable<task.Task["status"]>> = [];
      const off = client.tasks.watch(params).onChange((cached) => {
        if (!query.isLive(cached)) return;
        const { status } = cached;
        if (status?.variant === "loading") loading.push(status);
      });
      try {
        await client.tasks.retrieve(params);
        await client.statuses.set({
          owner: task.resourceID(t.key),
          name: "Task Status",
          variant: "success",
          message: "task started",
          time: TimeStamp.now(),
          details: {
            running: true,
            cmd: "",
            configHash: "deadbeef",
            rack: testRack.key,
            data: {},
          },
        });
        await expect
          .poll(() => {
            const cached = client.tasks.watch(params).getCached();
            if (!query.isLive(cached)) return undefined;
            return cached.status?.details.configHash;
          })
          .toBe("deadbeef");
        await setRackStatus(testRack.key, "success", "Driver is running");
        await client.tasks.executeCommand({ task: t.key, type: "stop" });
        await expect.poll(() => loading.length).toBeGreaterThan(0);
        expect(loading[0].name).toBe(t.name);
        expect(loading[0].message).toBe("Sending stop command");
        expect(loading[0].details.configHash).toBe("deadbeef");
        expect(loading[0].details.rack).toBe(testRack.key);
      } finally {
        off();
      }
    });

    it("writes no optimistic status for a task whose status the cache does not hold", async () => {
      const create = async (): Promise<task.Task> =>
        await testRack.createTask({
          name: `unheld-${id.create()}`,
          config: {},
          type: "pagerduty_alert",
        });
      const held = await create();
      const unheld = await create();
      const heldOwner = task.resourceID(held.key);
      const unheldOwner = task.resourceID(unheld.key);
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      await local.tasks.retrieve({ key: [held.key, unheld.key] });
      // A reconnect empties the status table while the task stays known.
      local.statuses.store.delete(statusKeyOf(unheldOwner));
      const heldKey = statusKeyOf(heldOwner);
      // One frame carries both commands, so the client handles them together.
      await client.tasks.executeCommand({
        commands: [
          { task: held.key, type: "stop" },
          { task: unheld.key, type: "stop" },
        ],
      });
      // A rack with no Driver goes down at its own pace, so the stand-in is a loading
      // status or the rack's warning.
      const standIn = (): boolean =>
        ["loading", "warning"].includes(
          local.statuses.ownedBy(heldOwner)?.variant ?? "",
        );
      await expect.poll(standIn).toBe(true);
      expect(local.statuses.ownedBy(heldOwner)?.key).toEqual(heldKey);
      expect(local.statuses.ownedBy(unheldOwner)).toBeUndefined();
    });

    it("stands the rack's problem in for a wait its Driver cannot answer", async () => {
      const down = await client.racks.create({ name: `down-${id.create()}` });
      const { t, key } = await createAlert(down, "down");
      await client.tasks.retrieve({ key: t.key });
      await setRackStatus(down.key, "warning", "no Driver here");
      // The store is watched directly so the assertion reads the write the command
      // makes. A subscribed query would let a refetch restore the stored status
      // first, and a poll would only ever see whichever landed last.
      const { promise: written, resolve: seeWrite } =
        Promise.withResolvers<status.Status>();
      const off = client.statuses.store.subscribe((event) => {
        // The creation-time "has not been deployed" placeholder echoes back over the
        // status stream at its own pace, so a disabled event is never the command's.
        if (event.variant === "set" && event.value.variant !== "disabled")
          seeWrite(event.value);
      }, key);
      try {
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        expect(await written).toMatchObject({
          variant: "warning",
          message: "no Driver here",
          details: { running: false },
        });
      } finally {
        off();
      }
    });

    it("fails a start of a task with no rack at once", async () => {
      const t = await client.tasks.create({
        name: `unassigned-${id.create()}`,
        config: {},
        type: "pagerduty_alert",
      });
      expect(t.rack).toBeUndefined();
      await client.tasks.retrieve({ key: t.key });
      const { promise: written, resolve: seeWrite } =
        Promise.withResolvers<status.Status>();
      const off = client.statuses.store.subscribe(
        (event) => {
          if (event.variant === "set" && event.value.variant !== "disabled")
            seeWrite(event.value);
        },
        statusKeyOf(task.resourceID(t.key)),
      );
      try {
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        expect(await written).toMatchObject({
          name: t.name,
          variant: "error",
          message: "Failed to start task",
          description:
            "The task has no Driver to run it. Select a device or a Driver for the " +
            "task, then start it again.",
          details: { running: false },
        });
      } finally {
        off();
      }
    });

    it("sends a loading status for a rack whose running Driver warns", async () => {
      const warned = await client.racks.create({ name: `warned-${id.create()}` });
      const { t, key } = await createAlert(warned, "warned");
      await client.tasks.retrieve({ key: t.key });
      await setRackStatus(warned.key, "warning", "Driver is degraded", true);
      const { promise: written, resolve: seeWrite } =
        Promise.withResolvers<status.Status>();
      const off = client.statuses.store.subscribe((event) => {
        if (event.variant === "set" && event.value.variant !== "disabled")
          seeWrite(event.value);
      }, key);
      try {
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        expect(await written).toMatchObject({
          variant: "loading",
          message: "Sending start command",
        });
      } finally {
        off();
      }
    });

    describe("a start that waits for its Driver", () => {
      const holdStart = async () => {
        await waitForStreamLive(client.connection);
        const r = await client.racks.create({ name: `held-${id.create()}` });
        const { t, key } = await createAlert(r, "held");
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(r.key);
        const before = client.statuses.store.get(key);
        await setRackStatus(r.key, "loading", "Driver is starting");
        await expect
          .poll(() => client.statuses.ownedBy(rack.resourceID(r.key))?.message)
          .toBe("Driver is starting");
        const wait = client.tasks.executeCommand({ task: t.key, type: "start" });
        wait.catch(() => {});
        await expect
          .poll(() => client.statuses.store.get(key))
          .toMatchObject({
            variant: "loading",
            message: "Waiting for the Driver to start",
            details: { running: true },
          });
        return { r, t, key, before, wait };
      };

      it("shows the wait, then the command", async () => {
        const { r, key, wait } = await holdStart();
        await setRackStatus(r.key, "success", "Driver is running");
        await wait;
        await expect
          .poll(() => client.statuses.store.get(key)?.message)
          .toBe("Sending start command");
      });

      it("puts the last status back when another client stops the task", async () => {
        const { t, key, before, wait } = await holdStart();
        const seen: (string | undefined)[] = [];
        const off = client.statuses.store.subscribe((event) => {
          if (event.variant === "set") seen.push(event.value.message);
        }, key);
        onTestFinished(off);
        await writer.tasks.executeCommand({ task: t.key, type: "stop" });
        await expect(wait).rejects.toThrow(task.StartSupersededError);
        expect(seen[0]).toBe(before?.message);
      });
    });

    it("moves a stand-in to the next problem of its rack", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "follow");
      await client.tasks.retrieve({ key: t.key });
      await setRackAliveAfterEcho(dying.key);
      await setRackStatus(dying.key, "warning", "Rack status unknown");
      await expect
        .poll(() => client.statuses.ownedBy(rack.resourceID(dying.key))?.message)
        .toBe("Rack status unknown");
      await client.tasks.executeCommand({ task: t.key, type: "start" });
      await expect
        .poll(() => client.statuses.store.get(key)?.message)
        .toBe("Rack status unknown");
      await setRackStatus(dying.key, "warning", "Driver not running");
      await expect
        .poll(() => client.statuses.store.get(key)?.message)
        .toBe("Driver not running");
    });

    it("keeps a stand-in through a fetch of its task", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "fetched");
      await client.tasks.retrieve({ key: t.key });
      await setRackAliveAfterEcho(dying.key);
      await client.tasks.executeCommand({ task: t.key, type: "start" });
      await setRackStatus(dying.key, "warning", "Driver not running");
      await expect
        .poll(() => client.statuses.store.get(key)?.message)
        .toBe("Driver not running");
      await client.tasks.retrieve({ rack: dying.key });
      expect(client.statuses.store.get(key)?.message).toBe("Driver not running");
    });

    it("stands the rack's problem in once its Driver goes down during a wait", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "dying");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(dying.key);
        fakeTimeouts();
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        await loading;
        await setRackStatus(dying.key, "warning", "no Driver here");
        await expect
          .poll(() => client.statuses.store.get(key)?.message)
          .toBe("no Driver here");
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "warning",
          message: "no Driver here",
          details: { running: false },
        });
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("keeps a reply stored in the same batch as its rack's outage", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "batched");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(dying.key);
        const cmdKey = await client.tasks.executeCommand({
          task: t.key,
          type: "start",
        });
        await loading;
        const outage: rack.Status = {
          key: statusKeyOf(rack.resourceID(dying.key)),
          owner: rack.resourceID(dying.key),
          name: "Rack Status",
          variant: "warning",
          message: "no Driver here",
          description: "",
          time: TimeStamp.now(),
          labels: [],
          details: { running: false },
        };
        const reply = createTaskStatus(t, "success", "Started task", cmdKey);
        // The outage's event is delivered first, after both values are stored.
        client.statuses.store.batch(() => {
          client.statuses.store.set(outage);
          client.statuses.store.set(reply);
        });
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "success",
          message: "Started task",
        });
      } finally {
        off();
      }
    });

    it("gives up on a command no Driver answers", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "deadline");
      // The status store is watched directly, leaving no subscribed query behind:
      // winding the clock forward would otherwise reach the cache streamer's
      // reconcile, whose refetch replaces the very status under test.
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        fakeTimeouts();
        const placeholder = client.statuses.store.get(key);
        if (placeholder == null)
          throw new Error("no creation placeholder in the store");
        expect(placeholder.variant).toBe("disabled");
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        await loading;
        // The creation placeholder echoes back over the stream at its own pace; a stale
        // echo landing after the command must not cancel the deadline.
        client.statuses.store.set(key, { ...placeholder });
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "warning",
          message: "No response to the start command",
          details: { running: false },
        });
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    describe("a command sent while the Driver is away", () => {
      // Once it is back, the Driver sends the status of each task again, with no
      // command.
      const resent = (
        t: task.Task,
        running: boolean,
        overrides: Partial<task.Status> = {},
      ): task.Status => {
        const stat = createTaskStatus(t, "success", `resent-${id.create()}`);
        return {
          ...stat,
          ...overrides,
          details: { ...stat.details, running, configHash: t.configHash },
        };
      };
      const send = async (name: string, type: string, running: boolean) => {
        const r = await client.racks.create({ name: `away-${id.create()}` });
        const { t, key } = await createAlert(r, name);
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(r.key);
        await writeAndSee(resent(t, running));
        await setRackStatus(r.key, "warning", "Driver not running");
        await expect
          .poll(() => client.statuses.ownedBy(rack.resourceID(r.key))?.message)
          .toBe("Driver not running");
        const cmd = await client.tasks.executeCommand({ task: t.key, type });
        await expect
          .poll(() => client.statuses.store.get(key)?.message)
          .toBe("Driver not running");
        return { t, key, cmd, rack: r };
      };
      const lostStop = {
        variant: "warning",
        message: "No response to the stop command",
        description:
          "The Driver was away from the Core and may not have got the command. The task still runs. Stop it again.",
        details: { running: true },
      };

      it("says that a stop was lost when the task's status comes first", async () => {
        const { t, key, cmd } = await send("task-first", "stop", true);
        await writer.statuses.set(resent(t, true));
        await expect
          .poll(() => client.statuses.store.get(key))
          .toMatchObject({ ...lostStop, details: { cmd, running: true } });
      });

      it("says that a stop was lost when the rack's status comes first", async () => {
        const { t, key, rack: r } = await send("rack-first", "stop", true);
        await setRackAliveAfterEcho(r.key);
        await writer.statuses.set(resent(t, true));
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
      });

      it("keeps the wait through the Core's outage copy", async () => {
        const { t, key, rack: r } = await send("copy", "stop", true);
        await writeAndSee(
          resent(t, false, { variant: "warning", message: "Task stopped responding" }),
        );
        await setRackAliveAfterEcho(r.key);
        await writer.statuses.set(resent(t, true));
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
      });

      it("keeps the warning of a lost stop for as long as the task runs", async () => {
        const { t, key, rack: r } = await send("sticky", "stop", true);
        await setRackAliveAfterEcho(r.key);
        await writer.statuses.set(resent(t, true));
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
        const later = resent(t, true);
        const seen = Promise.withResolvers<void>();
        const repeated: string[] = [];
        const off = client.statuses.onWrite((s, { local }) => {
          if (local && s.key === key) repeated.push(s.message);
          if (s.message === later.message) seen.resolve();
        });
        await writer.statuses.set(later);
        await seen.promise;
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
        off();
        expect(repeated).toEqual([]);
        await writeAndSee(resent(t, false));
        await writeAndSee(resent(t, true));
      });

      it("hands the warning to write handlers after the Driver's status", async () => {
        const { t, key, rack: r } = await send("order", "stop", true);
        await setRackAliveAfterEcho(r.key);
        const written: string[] = [];
        const off = client.statuses.onWrite((s) => {
          if (s.key === key) written.push(s.message);
        });
        onTestFinished(off);
        const back = resent(t, true);
        await writer.statuses.set(back);
        await expect.poll(() => written).toEqual([back.message, lostStop.message]);
      });

      it("says that a stop was lost once the start it should have ended ends", async () => {
        const { t, key, rack: r } = await send("starting", "stop", false);
        fakeTimeouts();
        onTestFinished(() => {
          vi.useRealTimers();
        });
        await setRackAliveAfterEcho(r.key);
        await writeAndSee(
          resent(t, false, { variant: "loading", message: "Starting task" }),
        );
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)?.message).toBe("Starting task");
        await writer.statuses.set(resent(t, true));
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
      });

      it("shows nothing for a lost stop of a task that no longer runs", async () => {
        const { t, rack: r } = await send("stopped", "stop", true);
        await setRackAliveAfterEcho(r.key);
        await writeAndSee(resent(t, false));
      });

      it("never covers an error of the Driver", async () => {
        const { t, key, rack: r } = await send("failed", "stop", true);
        await setRackAliveAfterEcho(r.key);
        await writeAndSee(resent(t, true, { variant: "error", message: "Failed" }));
        await writer.statuses.set(resent(t, true));
        await expect.poll(() => client.statuses.store.get(key)).toMatchObject(lostStop);
      });

      it("ends the wait when the Driver answers a later command", async () => {
        const { t, rack: r } = await send("later", "stop", true);
        await setRackAliveAfterEcho(r.key);
        const later = createTaskStatus(t, "success", "Scanned", id.create());
        await writeAndSee(later);
        await writeAndSee(resent(t, true));
      });

      it("asks to start a task that does not run again", async () => {
        const { t, key, rack: r } = await send("start", "start", false);
        await setRackAliveAfterEcho(r.key);
        await writer.statuses.set(resent(t, false));
        await expect
          .poll(() => client.statuses.store.get(key))
          .toMatchObject({
            variant: "warning",
            message: "No response to the start command",
            description:
              "The Driver was away from the Core and may not have got the command. Start the task again.",
            details: { running: false },
          });
      });

      it("says that a task runs its last deployed config after a lost redeploy", async () => {
        const { t, key, rack: r } = await send("redeploy", "start", true);
        await setRackAliveAfterEcho(r.key);
        const old = resent(t, true);
        await writer.statuses.set({
          ...old,
          details: { ...old.details, configHash: "deployed" },
        });
        await expect
          .poll(() => client.statuses.store.get(key))
          .toMatchObject({
            message: "No response to the start command",
            description:
              "The Driver was away from the Core and may not have got the command. The task still runs its last deployed config. Start it again.",
            details: { running: true, configHash: "deployed" },
          });
      });
    });

    it("keeps a running task running when no Driver answers its redeploy", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "redeploy");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        const running = createTaskStatus(t, "success", "Started task");
        await writeAndSee({
          ...running,
          details: { ...running.details, configHash: "deployed" },
        });
        fakeTimeouts();
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        await loading;
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "warning",
          message: "No response to the start command",
          details: { running: true, configHash: "deployed" },
        });
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("hands the rack's stand-in reply to write handlers", async () => {
      const down = await client.racks.create({ name: `down-${id.create()}` });
      const { t, key } = await createAlert(down, "down");
      await client.tasks.retrieve({ key: t.key });
      await setRackStatus(down.key, "warning", "no Driver here");
      const { promise: written, resolve: seeWrite } =
        Promise.withResolvers<status.Status>();
      const off = client.statuses.onWrite((s) => {
        if (s.key === key && s.variant === "warning") seeWrite(s);
      });
      try {
        const cmd = await client.tasks.executeCommand({ task: t.key, type: "start" });
        expect(await written).toMatchObject({
          message: "no Driver here",
          details: { cmd, running: false },
        });
      } finally {
        off();
      }
    });

    it("hands the loading status of a command to write handlers", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "loading");
      const { promise: written, resolve: seeWrite } =
        Promise.withResolvers<status.Status>();
      const off = client.statuses.onWrite((s) => {
        if (s.key === key && s.variant === "loading") seeWrite(s);
      });
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        await client.tasks.executeCommand({ task: t.key, type: "start" });
        expect(await written).toMatchObject({ message: "Sending start command" });
      } finally {
        off();
      }
    });

    it("hands the no-response warning to write handlers as the reply", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "deadline");
      const { loading, off: offLoading } = watchLoading(key);
      const written: status.Status[] = [];
      const offWrite = client.statuses.onWrite((s) => {
        if (s.key === key) written.push(s);
      });
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        fakeTimeouts();
        const cmd = await client.tasks.executeCommand({ task: t.key, type: "start" });
        await loading;
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(written.at(-1)).toMatchObject({
          variant: "warning",
          message: "No response to the start command",
          details: { cmd, running: false },
        });
      } finally {
        vi.useRealTimers();
        offLoading();
        offWrite();
      }
    });

    it("keeps a reply stamped by a Driver clock behind this client's", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "skew");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        fakeTimeouts();
        const cmdKey = await client.tasks.executeCommand({
          task: t.key,
          type: "start",
        });
        await loading;
        // The Driver stamps its reply with its own clock, which here runs a minute
        // behind. The reply names the command, so it answers it all the same.
        const reply = createTaskStatus(
          t,
          "success",
          "Started task",
          cmdKey,
          TimeStamp.now().sub(TimeSpan.minutes(1)),
        );
        await writeAndSee(reply);
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "success",
          message: "Started task",
          details: { running: true, cmd: cmdKey },
        });
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("keeps a status that follows the reply before the deadline", async () => {
      const alive = await createRunningRack(client);
      const { t, key } = await createAlert(alive, "follow-up");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(alive.key);
        fakeTimeouts();
        const cmdKey = await client.tasks.executeCommand({
          task: t.key,
          type: "start",
        });
        await loading;
        const reply = createTaskStatus(t, "success", "Started task", cmdKey);
        await writeAndSee(reply);
        // The Driver clears cmd on the statuses that follow its reply, so a hardware
        // warning before the deadline carries none. The reply already answered.
        const warning: task.Status = {
          ...reply,
          variant: "warning",
          message: "Sensor out of range",
          time: TimeStamp.now(),
          details: { ...reply.details, cmd: "" },
        };
        await writeAndSee(warning);
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          variant: "warning",
          message: "Sensor out of range",
          details: { running: true, cmd: "" },
        });
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("stands the rack's problem in after the Driver acknowledges a start", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "acknowledged");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(dying.key);
        fakeTimeouts();
        const cmdKey = await client.tasks.executeCommand({
          task: t.key,
          type: "start",
        });
        await loading;
        await writeAndSee(createTaskStatus(t, "loading", "Starting task", cmdKey));
        await vi.advanceTimersByTimeAsync(COMMAND_DEADLINE.milliseconds);
        expect(client.statuses.store.get(key)).toMatchObject({
          message: "Starting task",
        });
        await setRackStatus(dying.key, "warning", "no Driver here");
        await expect
          .poll(() => client.statuses.store.get(key)?.message)
          .toBe("no Driver here");
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("stops standing the rack's problem in two minutes after a loading reply", async () => {
      const dying = await client.racks.create({ name: `dying-${id.create()}` });
      const { t, key } = await createAlert(dying, "lost");
      const { loading, off } = watchLoading(key);
      try {
        await client.tasks.retrieve({ key: t.key });
        await setRackAliveAfterEcho(dying.key);
        fakeTimeouts();
        const cmdKey = await client.tasks.executeCommand({
          task: t.key,
          type: "start",
        });
        await loading;
        await writeAndSee(createTaskStatus(t, "loading", "Starting task", cmdKey));
        await vi.advanceTimersByTimeAsync(TimeSpan.minutes(2).milliseconds);
        await setRackStatus(dying.key, "warning", "no Driver here");
        await expect
          .poll(() => client.statuses.ownedBy(rack.resourceID(dying.key))?.message)
          .toBe("no Driver here");
        expect(client.statuses.store.get(key)?.message).toBe("Starting task");
      } finally {
        vi.useRealTimers();
        off();
      }
    });

    it("keeps a status that streams in during a fetch, whatever its time", async () => {
      const { t, key } = await createAlert(testRack, "fence");
      const local = createTestClient();
      await local.connect();
      await waitForStreamLive(local.connection);
      const { responded, release } = holdResponses(local, "/task/retrieve");
      const fetching = local.tasks.retrieve({ key: t.key });
      await responded;
      // Stamped by a Driver clock a minute behind the Core's, so only arrival order
      // makes it the newer status.
      const streamed = createTaskStatus(
        t,
        "success",
        "Started task",
        "",
        TimeStamp.now().sub(TimeSpan.minutes(1)),
      );
      await writer.statuses.set(streamed);
      await expect
        .poll(() => local.statuses.store.get(key)?.message)
        .toBe(streamed.message);
      release();
      await fetching;
      expect(local.statuses.store.get(key)).toMatchObject({
        variant: "success",
        message: "Started task",
      });
    });

    it("applies another client's config set to a cached task", async () => {
      const t = await testRack.createTask({
        name: `set-config-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const remote = createTestClient();
      // Actions are the only thing that refreshes a reading client's cache, so a write
      // before its stream goes live is never seen.
      await waitForStreamLive(remote.connection);
      const params = { key: t.key };
      const off = remote.tasks.watch(params).onChange(vi.fn());
      try {
        expect((await remote.tasks.retrieve(params)).config).toMatchObject({
          routingKey: ROUTING_KEY,
        });
        expect(
          await client.tasks.dispatch(
            t.key,
            task.set({
              path: ["config"],
              value: { ...(t.payload.config as object), routingKey: OTHER_ROUTING_KEY },
            }),
          ),
        ).toBe(true);
        await expect
          .poll(() => {
            const cached = remote.tasks.watch(params).getCached();
            return query.isLive(cached) ? cached.config : undefined;
          })
          .toMatchObject({ routingKey: OTHER_ROUTING_KEY });
      } finally {
        off();
      }
    });

    it("applies another client's dispatch to a cached task with its hash", async () => {
      const remote = createTestClient();
      await waitForStreamLive(remote.connection);
      const t = await testRack.createTask({
        name: `dispatch-remote-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const params = { key: t.key };
      const off = remote.tasks.watch(params).onChange(vi.fn());
      try {
        await remote.tasks.retrieve(params);
        expect(
          await client.tasks.dispatch(
            t.key,
            task.set({ path: ["config", "routingKey"], value: OTHER_ROUTING_KEY }),
          ),
        ).toBe(true);
        const stored = await createTestClient().tasks.retrieve(t.key);
        await expect
          .poll(() => {
            const cached = remote.tasks.watch(params).getCached();
            if (!query.isLive(cached)) return undefined;
            return { config: cached.config, configHash: cached.configHash };
          })
          .toEqual({ config: stored.config, configHash: stored.configHash });
      } finally {
        off();
      }
    });

    it("ingests an uncached task moved onto a subscribed rack", async () => {
      const remote = createTestClient();
      await waitForStreamLive(remote.connection);
      const source = await client.racks.create({ name: `set-move-src-${id.create()}` });
      const dest = await client.racks.create({ name: `set-move-dest-${id.create()}` });
      const t = await source.createTask({
        name: `set-move-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const list = remote.tasks.watch({ where: { rack: { eq: dest.key } } });
      const off = list.onChange(vi.fn());
      try {
        expect((await list.retrieve()).records).toHaveLength(0);
        expect(
          await client.tasks.dispatch(
            t.key,
            task.set({ path: ["rack"], value: dest.key }),
          ),
        ).toBe(true);
        await expect
          .poll(() => {
            const records = list.getCached()?.records;
            return records?.find((v) => v.key === t.key)?.config;
          })
          .toMatchObject({ routingKey: ROUTING_KEY });
      } finally {
        off();
      }
    });

    it("takes a change to a task the user cannot read with no fetch or error", async () => {
      const readable = await testRack.createTask({
        name: `set-readable-${id.create()}`,
        config: { routingKey: ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const denied = await testRack.createTask({
        name: `set-denied-${id.create()}`,
        config: { routingKey: OTHER_ROUTING_KEY },
        type: "pagerduty_alert",
      });
      const onError = vi.fn();
      const remote = await createTestClientWithPolicy(
        client,
        {
          name: "set-readable",
          objects: [
            channel.TYPE_RESOURCE_ID,
            framer.TYPE_RESOURCE_ID,
            task.resourceID(readable.key),
          ],
          actions: ["retrieve"],
        },
        onError,
      );
      await waitForStreamLive(remote.connection);
      const params = { key: readable.key };
      const off = remote.tasks.watch(params).onChange(vi.fn());
      try {
        await remote.tasks.retrieve(params);
        const fetches = recordResponses(remote, "/task/retrieve");
        await client.tasks.rename(denied.key, `${denied.name}-renamed`);
        // Both changes stream on one channel, so the readable rename lands last.
        const name = `set-readable-renamed-${id.create()}`;
        await client.tasks.rename(readable.key, name);
        await expect
          .poll(() => {
            const cached = remote.tasks.watch(params).getCached();
            return query.isLive(cached) ? cached.name : undefined;
          })
          .toBe(name);
        expect(fetches).toHaveLength(0);
        expect(onError).not.toHaveBeenCalled();
        expect(remote.tasks.watch({ key: denied.key }).getCached()).toBeUndefined();
      } finally {
        off();
      }
    });
  });
});

describe("drifted", () => {
  // Both hashes are server-assigned and opaque here; the client only compares them.
  const DEPLOYED = "2de66015b3bdded8";
  const EDITED = "0000000000000000";
  const newPayload = (overrides: {
    running?: boolean;
    taskHash?: string;
    statusHash?: string;
    statusRack?: number;
    hasStatus?: boolean;
  }): task.Payload => {
    const key = uuid.create();
    const {
      running = true,
      taskHash = DEPLOYED,
      statusHash = DEPLOYED,
      statusRack = 1,
      hasStatus = true,
    } = overrides;
    return {
      key,
      handle: "test",
      rack: 1,
      name: "test",
      type: "test",
      config: { rate: 50, port: 8080, host: "localhost" },
      configHash: taskHash,
      internal: false,
      tares: [],
      status: hasStatus
        ? task.statusZ().parse({
            message: "running",
            variant: "success",
            details: { running, configHash: statusHash, rack: statusRack },
          })
        : undefined,
    };
  };

  it("should not drift when the deployed hash and rack match the task", () => {
    expect(task.drifted(newPayload({}))).toBe(false);
  });

  it("should drift when the stored hash differs from the deployed hash", () => {
    expect(task.drifted(newPayload({ taskHash: EDITED }))).toBe(true);
  });

  it("should drift when the task moved racks while running", () => {
    expect(task.drifted(newPayload({ statusRack: 2 }))).toBe(true);
  });

  it("should never drift when the task is not running", () => {
    expect(task.drifted(newPayload({ running: false, taskHash: EDITED }))).toBe(false);
  });

  it("should never drift without a status", () => {
    expect(task.drifted(newPayload({ hasStatus: false }))).toBe(false);
  });

  it("should never drift when the deployed hash is unknown", () => {
    // The optimistic command-loading status reports running with an empty hash.
    expect(task.drifted(newPayload({ statusHash: "", taskHash: EDITED }))).toBe(false);
    expect(task.drifted(newPayload({ statusHash: "", statusRack: 2 }))).toBe(false);
  });
});

describe("status composition", () => {
  it("should compose without a predicate scan of the status table", async () => {
    const testRack = await client.racks.create({ name: "status-scan-pin" });
    const t = await testRack.createTask({
      name: `test ${id.create()}`,
      config: { routingKey: ROUTING_KEY },
      type: "pagerduty_alert",
    });
    const communicatedStatus = createStoppedStatus(t, testRack.key);
    const spy = vi.spyOn(client.statuses.store, "get");
    onTestFinished(() => spy.mockRestore());
    await client.statuses.set(communicatedStatus);
    await expect
      .poll(async () => {
        const retrieved = await client.tasks.retrieve({
          key: t.key,
          includeStatus: true,
        });
        return retrieved.status?.variant === communicatedStatus.variant;
      })
      .toBe(true);
    for (const [arg] of spy.mock.calls) expect(typeof arg).not.toBe("function");
  });
});
