// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AccessDeniedError, channel } from "@synnaxlabs/client";
import {
  createOldChannels,
  createTestClient,
  createTestClientWithPolicy,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { array } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";

const client = createTestClient();
const MISSING_KEY = 4294967295;

const createChannel = async (name: string, dataType = "float64") =>
  await client.channels.create({ name, dataType });

const createField = (
  key: string,
  pointer: string,
  dataType = "float64",
): Task.ReadChannelField => ({ key, pointer, channel: 0, name: "", dataType });

/** Plans and applies the channels of one source, as deploying does. */
const configure = async ({
  stored,
  ...args
}: Omit<Task.PlanReadChannelsArgs<Task.ReadChannelField>, "planner" | "props"> & {
  stored?: Task.StoredChannels;
}): Promise<void> => {
  const plan = await Task.planChannels(client, (planner) =>
    Task.planReadChannels({ ...args, planner, props: stored?.read[stored.key] }),
  );
  await Task.applyReadChannels(client, plan, args.fields, stored);
};

describe("channels", () => {
  describe("applyReadChannels", () => {
    it("should create a channel for each field, and no other channel", async () => {
      const prefix = uniqueName("src");
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [
        createField("f1", "/temperature"),
        createField("f2", "/label", "string"),
        createField("ts", "/ts", "timestamp"),
      ];
      await configure({ stored: { read, key: "src" }, fields, namePrefix: prefix });
      const created = await client.channels.retrieve({
        where: { name: { regex: `^${prefix}` } },
      });
      expect(
        Object.fromEntries(created.map((ch) => [ch.name, [ch.key, ch.virtual]])),
      ).toEqual({
        [`${prefix}_temperature`]: [fields[0].channel, false],
        [`${prefix}_label`]: [fields[1].channel, true],
        [`${prefix}_ts`]: [fields[2].channel, false],
      });
      expect(created.map(({ index }) => index)).toEqual([0, 0, 0]);
      expect(read.src.channels).toEqual({
        "/temperature": fields[0].channel,
        "/label": fields[1].channel,
        "/ts": fields[2].channel,
      });
    });

    it("should store a string field when the caller says that it is not virtual", async () => {
      const fields = [createField("f1", "/label", "string")];
      await configure({
        fields,
        namePrefix: uniqueName("src"),
        virtual: () => false,
      });
      expect((await client.channels.retrieve(fields[0].channel)).virtual).toBe(false);
    });

    it("should number a new channel whose name the Core holds", async () => {
      const prefix = uniqueName("src");
      await createChannel(`${prefix}_temperature`);
      await createChannel(`${prefix}_temperature_2`);
      const fields = [createField("f1", "/temperature")];
      await configure({ fields, namePrefix: prefix });
      const data = await client.channels.retrieve(fields[0].channel);
      expect(data.name).toBe(`${prefix}_temperature_3`);
    });

    it("should give a field the channel it creates before a later create fails", async () => {
      const prefix = uniqueName("src");
      const read: Record<string, Task.ReadChannelProps> = { src: { channels: {} } };
      const fields = [
        createField("f1", "/label", "string"),
        createField("f2", "/temperature"),
      ];
      const original = client.channels.create.bind(client.channels);
      const create = vi
        .spyOn(client.channels, "create")
        .mockImplementation(async (channels, options) => {
          if (
            array.toArray(channels).some(({ name }) => name === `${prefix}_temperature`)
          )
            throw new Error("connection lost");
          return await original(channels, options);
        });
      await expect(
        configure({
          stored: { read, key: "src" },
          fields,
          namePrefix: prefix,
        }),
      ).rejects.toThrow("connection lost");
      create.mockRestore();
      expect((await client.channels.retrieve(fields[0].channel)).name).toBe(
        `${prefix}_label`,
      );
      expect(fields[1].channel).toBe(0);
    });

    describe("replacement", () => {
      /** Configures a field whose new channel replaces old. */
      const replace = async (prefix: string, old: number) => {
        const fields = [{ ...createField("f1", "/mode", "string"), replaces: old }];
        await configure({
          fields,
          namePrefix: prefix,
        });
        return await client.channels.retrieve(fields[0].channel);
      };

      it("should move a replaced channel to a numbered name and keep the plain name", async () => {
        const prefix = uniqueName("src");
        const old = await createChannel(`${prefix}_mode`);
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(`${prefix}_mode_2`);
      });

      it("should leave a replaced channel that the user renamed", async () => {
        const prefix = uniqueName("src");
        const old = await createChannel(uniqueName("custom"));
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(old.name);
      });

      it("should number the new channel when another channel holds its name", async () => {
        const prefix = uniqueName("src");
        const other = await createChannel(`${prefix}_mode`);
        const old = await createChannel(uniqueName("custom"));
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode_2`);
        expect((await client.channels.retrieve(other.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(old.name);
      });
    });

    it("should create no channel for a disabled field", async () => {
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [{ ...createField("f1", "/temperature"), disabled: true }];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
      });
      expect(read).toEqual({});
      expect(fields[0].channel).toBe(0);
    });

    it("should keep a field channel that exists and reuse a stored one", async () => {
      const own = await createChannel(uniqueName("own"));
      const stored = await createChannel(uniqueName("stored"));
      const read: Record<string, Task.ReadChannelProps> = {
        src: { channels: { "/stored": stored.key } },
      };
      const fields = [
        { ...createField("f1", "/own"), channel: own.key },
        createField("f2", "/stored"),
      ];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
      });
      expect(read).toEqual({ src: { channels: { "/stored": stored.key } } });
      expect(fields.map(({ channel }) => channel)).toEqual([own.key, stored.key]);
    });

    it("should store nothing when each field of an unstored source has a channel", async () => {
      const own = await createChannel(uniqueName("own"));
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [{ ...createField("f1", "/own"), channel: own.key }];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
      });
      expect(read).toEqual({});
    });

    it("should give a new field no index beside channels of an older release", async () => {
      const [index] = await createOldChannels(client, [
        {
          name: uniqueName("idx"),
          dataType: "timestamp",
          isIndex: true,
        },
      ]);
      const [old] = await createOldChannels(client, [
        {
          name: uniqueName("old"),
          dataType: "float64",
          index: index.key,
        },
      ]);
      const fields = [
        { ...createField("f1", "/old"), channel: old.key },
        createField("f2", "/new"),
      ];
      await configure({ fields, namePrefix: uniqueName("src") });
      expect(fields[0].channel).toBe(old.key);
      expect(await client.channels.retrieve(fields[1].channel)).toMatchObject({
        index: 0,
        virtual: false,
      });
    });
  });

  describe("planReadChannels", () => {
    it("should plan the channels of a source without writing to the Core", async () => {
      const prefix = uniqueName("src");
      await createChannel(`${prefix}_temperature`);
      const props: Task.ReadChannelProps = { channels: {} };
      const fields = [
        createField("f1", "/temperature"),
        createField("ts", "/ts", "timestamp"),
      ];
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({
          planner,
          props,
          fields,
          namePrefix: prefix,
        }),
      );
      expect(plan).toEqual({
        props: { channels: {} },
        channels: {},
        creates: [
          { key: "f1", name: `${prefix}_temperature_2`, virtual: false },
          { key: "ts", name: `${prefix}_ts`, virtual: false },
        ],
        renames: [],
      });
      expect(fields.map(({ channel }) => channel)).toEqual([0, 0]);
      expect(props).toEqual({ channels: {} });
      expect(
        await client.channels.retrieve([`${prefix}_temperature_2`, `${prefix}_ts`]),
      ).toEqual([]);
    });

    it("should plan to move a replaced channel off the name of its replacement", async () => {
      const prefix = uniqueName("src");
      const old = await createChannel(`${prefix}_mode`);
      const fields = [{ ...createField("f1", "/mode", "string"), replaces: old.key }];
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({ planner, fields, namePrefix: prefix }),
      );
      expect(plan.renames).toEqual([{ key: old.key, name: `${prefix}_mode_2` }]);
      expect(plan.creates).toEqual([
        { key: "f1", name: `${prefix}_mode`, virtual: true },
      ]);
      expect((await client.channels.retrieve(old.key)).name).toBe(`${prefix}_mode`);
    });

    it("should plan a new channel for a field whose channel is gone", async () => {
      const prefix = uniqueName("src");
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({
          planner,
          fields: [{ ...createField("v", "/v", "string"), channel: MISSING_KEY }],
          namePrefix: prefix,
        }),
      );
      expect(plan.channels).toEqual({});
      expect(plan.creates).toEqual([{ key: "v", name: `${prefix}_v`, virtual: true }]);
    });

    it("should number a name that an earlier plan of the same planner claims", async () => {
      const name = uniqueName("temperature");
      const plans = await Task.planChannels(client, (planner) =>
        ["a", "b"].map((source) =>
          Task.planReadChannels({
            planner,
            fields: [{ ...createField("f1", "/temperature"), name }],
            namePrefix: source,
          }),
        ),
      );
      expect(plans.map(({ creates }) => creates)).toEqual([
        [{ key: "f1", name, virtual: false }],
        [{ key: "f1", name: `${name}_2`, virtual: false }],
      ]);
    });
  });

  describe("planChannels", () => {
    it("should retrieve channels 2 times for a task with many sources", async () => {
      const prefix = uniqueName("src");
      const taken = await createChannel(`${prefix}_s0_v`);
      const sources = Array.from({ length: 20 }, (_, i) => ({
        props: { channels: { "/v": i === 1 ? taken.key : 0 } },
        fields: [createField("v", "/v")],
        namePrefix: `${prefix}_s${i}`,
      }));
      const fresh = createTestClient();
      try {
        await waitForStreamLive(fresh.connection);
        const send = spyOnSend(fresh);
        const plans = await Task.planChannels(fresh, (planner) =>
          sources.map((s) => Task.planReadChannels({ ...s, planner })),
        );
        expect(requestsTo(send, "/channel/retrieve")).toHaveLength(2);
        expect(plans[0].creates).toEqual([
          { key: "v", name: `${prefix}_s0_v_2`, virtual: false },
        ]);
        expect(plans[1].creates).toEqual([]);
        expect(plans[1].channels).toEqual({ v: taken.key });
        expect(plans[19].creates).toEqual([
          { key: "v", name: `${prefix}_s19_v`, virtual: false },
        ]);
      } finally {
        await fresh.close();
      }
    });

    describe("with a channel that the caller cannot retrieve", () => {
      const restrict = async () => {
        const [allowed, blocked] = await client.channels.create([
          { name: uniqueName("allowed"), dataType: "float64", virtual: true },
          { name: uniqueName("blocked"), dataType: "float64", virtual: true },
        ]);
        const restricted = await createTestClientWithPolicy(client, {
          name: "plan",
          objects: [channel.resourceID(allowed.key)],
          actions: ["retrieve"],
        });
        return { allowed, blocked, restricted };
      };

      it("should plan it as missing through retrieveVisible", async () => {
        const { allowed, blocked, restricted } = await restrict();
        try {
          const planned = await Task.planChannels(restricted, (planner) => [
            planner.retrieveVisible(allowed.key)?.key,
            planner.retrieveVisible(blocked.key),
          ]);
          expect(planned).toEqual([allowed.key, null]);
        } finally {
          await restricted.close();
        }
      });

      it("should fail to plan it through retrieve", async () => {
        const { allowed, blocked, restricted } = await restrict();
        try {
          await expect(
            Task.planChannels(restricted, (planner) => [
              planner.retrieve(allowed.key),
              planner.retrieve(blocked.key),
            ]),
          ).rejects.toThrow(AccessDeniedError);
        } finally {
          await restricted.close();
        }
      });

      it("should fail when a plan reads it through both", async () => {
        const { blocked, restricted } = await restrict();
        try {
          await expect(
            Task.planChannels(restricted, (planner) => [
              planner.retrieveVisible(blocked.key),
              planner.retrieve(blocked.key),
            ]),
          ).rejects.toThrow(AccessDeniedError);
        } finally {
          await restricted.close();
        }
      });
    });

    it("should throw when a plan reads a key only after the load", async () => {
      const [data, other] = await client.channels.create([
        { name: uniqueName("data"), dataType: "float64", virtual: true },
        { name: uniqueName("other"), dataType: "float64", virtual: true },
      ]);
      await expect(
        Task.planChannels(client, (planner) =>
          planner.retrieve(data.key) == null ? null : planner.retrieve(other.key),
        ),
      ).rejects.toThrow(
        `a channel plan read keys [${other.key}] and names [] only after its load`,
      );
    });
  });

  describe("planCommandChannels", () => {
    it("should plan the name that deploying gives each new command channel, in deploy order", async () => {
      const held = uniqueName("cmd");
      await client.channels.create({ name: held, dataType: "float64", virtual: true });
      const free = uniqueName("cmd");
      const specs = ["/a", "/b", "/c"].map((propertiesKey, i) => ({
        propertiesKey,
        channel: 0,
        name: i === 0 ? held : free,
        dataType: "float64",
      }));
      const planned = await Task.planChannels(client, (planner) =>
        Task.planCommandChannels(planner, {}, specs),
      );
      expect(planned).toEqual(
        new Map([
          ["/a", { creates: `${held}_2` }],
          ["/b", { creates: free }],
          ["/c", { creates: `${free}_2` }],
        ]),
      );
      const write: Record<string, number> = {};
      for (const spec of specs) await Task.configureCommandChannel(client, write, spec);
      for (const [key, plan] of planned)
        expect((await client.channels.retrieve(write[key])).name).toBe(
          Task.newCommandChannelName(plan),
        );
    });

    it("should plan to keep the stored channel of a target with no channel", async () => {
      const ch = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "string",
        virtual: true,
      });
      const planned = await Task.planChannels(client, (planner) =>
        Task.planCommandChannels(planner, { "/cmd": ch.key }, [
          { propertiesKey: "/cmd", channel: 0, name: ch.name, dataType: "string" },
        ]),
      );
      expect(planned).toEqual(new Map([["/cmd", { keeps: ch.key }]]));
    });
  });

  describe("configureCommandChannel", () => {
    it("should adopt the channel of the target and store it", async () => {
      const ch = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "string",
        virtual: true,
      });
      const write = {};
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: ch.key,
        name: "unused",
        dataType: "string",
      });
      expect(key).toBe(ch.key);
      expect(write).toEqual({ "/cmd": ch.key });
    });

    it("should reuse the stored channel of a target with none", async () => {
      const ch = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "string",
        virtual: true,
      });
      const write = { "/cmd": ch.key };
      expect(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: 0,
          name: "unused",
          dataType: "string",
        }),
      ).toBe(ch.key);
      expect(write).toEqual({ "/cmd": ch.key });
    });

    it("should create a channel when neither exists", async () => {
      const name = uniqueName("cmd");
      const write = { "/cmd": MISSING_KEY };
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: 0,
        name,
        dataType: "uint8",
      });
      expect(write["/cmd"]).toBe(key);
      expect(await client.channels.retrieve(key)).toMatchObject({
        name,
        virtual: false,
        index: 0,
      });
      expect(await client.channels.retrieve([`${name}_time`])).toEqual([]);
    });

    it("should give a new channel the first free number when another target holds its name", async () => {
      const name = uniqueName("cmd");
      const held = await Task.configureCommandChannel(
        client,
        {},
        { propertiesKey: "/a", channel: 0, name, dataType: "float64" },
      );
      const write: Record<string, number> = {};
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/b",
        channel: 0,
        name,
        dataType: "float64",
      });
      expect(key).not.toBe(held);
      expect(write).toEqual({ "/b": key });
      expect((await client.channels.retrieve(key)).name).toBe(`${name}_2`);
    });

    it("should keep the former channel that has the name of a new one and suits", async () => {
      const name = uniqueName("cmd");
      const former = await Task.configureCommandChannel(
        client,
        {},
        { propertiesKey: "/old", channel: 0, name, dataType: "float64" },
      );
      const spec = {
        propertiesKey: "/new",
        channel: 0,
        name,
        dataType: "float64",
        dataTypes: ["float64"],
        former: [former],
      };
      expect(
        await Task.planChannels(client, (planner) =>
          Task.planCommandChannels(planner, {}, [spec]),
        ),
      ).toEqual(new Map([["/new", { keeps: former }]]));
      const write: Record<string, number> = {};
      expect(await Task.configureCommandChannel(client, write, spec)).toBe(former);
      expect(write).toEqual({ "/new": former });
    });

    it("should create a channel when no former channel has its name and suits", async () => {
      const name = uniqueName("cmd");
      const former = await Promise.all(
        [
          { propertiesKey: "/a", name: uniqueName("cmd"), dataType: "float64" },
          { propertiesKey: "/b", name, dataType: "string" },
        ].map(
          async (spec) =>
            await Task.configureCommandChannel(client, {}, { ...spec, channel: 0 }),
        ),
      );
      const key = await Task.configureCommandChannel(
        client,
        {},
        {
          propertiesKey: "/new",
          channel: 0,
          name,
          dataType: "float64",
          dataTypes: ["float64"],
          former,
        },
      );
      expect(former).not.toContain(key);
      expect((await client.channels.retrieve(key)).name).toBe(`${name}_2`);
    });

    it("should give a former channel to the first of two targets that take it", async () => {
      const name = uniqueName("cmd");
      const former = await Task.configureCommandChannel(
        client,
        {},
        { propertiesKey: "/old", channel: 0, name, dataType: "float64" },
      );
      const specs = ["/a", "/b"].map((propertiesKey) => ({
        propertiesKey,
        channel: 0,
        name,
        dataType: "float64",
        dataTypes: ["float64"],
        former: [former],
      }));
      const plans = await Task.planChannels(client, (planner) =>
        Task.planCommandChannels(planner, {}, specs),
      );
      expect(plans.get("/a")).toEqual({ keeps: former });
      expect(plans.get("/b")).toEqual({ creates: `${name}_2` });
      const write: Record<string, number> = {};
      const [a, b] = await Task.configureCommandChannels(client, write, specs);
      expect(a).toBe(former);
      expect((await client.channels.retrieve(b)).name).toBe(`${name}_2`);
      expect(write).toEqual({ "/a": former, "/b": b });
    });

    it("should report the channel of each target before a later one fails", async () => {
      const name = uniqueName("cmd");
      const specs = [
        { propertiesKey: "/a", channel: 0, name: `${name}_a`, dataType: "float64" },
        // The Core refuses a channel of no data type.
        { propertiesKey: "/b", channel: 0, name: `${name}_b`, dataType: "" },
      ];
      const onConfigured = vi.fn();
      await expect(
        Task.configureCommandChannels(client, {}, specs, onConfigured),
      ).rejects.toThrow("0.data_type: required");
      expect(onConfigured).toHaveBeenCalledOnce();
      const [i, key] = onConfigured.mock.calls[0];
      expect(i).toBe(0);
      expect((await client.channels.retrieve(key)).name).toBe(`${name}_a`);
    });

    it("should replace a channel that does not suit the target, and move it", async () => {
      const name = uniqueName("cmd");
      const write: Record<string, number> = {};
      const old = await client.channels.retrieve(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: 0,
          name,
          dataType: "int64",
        }),
      );
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: old.key,
        name,
        dataType: "float64",
        dataTypes: ["float32", "float64"],
      });
      expect(key).not.toBe(old.key);
      expect(write).toEqual({ "/cmd": key });
      const ch = await client.channels.retrieve(key);
      expect([ch.name, ch.dataType.toString()]).toEqual([name, "float64"]);
      expect((await client.channels.retrieve(old.key)).name).toBe(`${name}_2`);
    });

    it("should replace a stored channel that does not suit the target", async () => {
      const storedName = uniqueName("cmd");
      const stored = await client.channels.create({
        name: storedName,
        dataType: "int64",
        virtual: true,
      });
      const write = { "/cmd": stored.key };
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: 0,
        name: uniqueName("cmd"),
        dataType: "float64",
        dataTypes: ["float32", "float64"],
      });
      expect(key).not.toBe(stored.key);
      expect(write).toEqual({ "/cmd": key });
      expect((await client.channels.retrieve(stored.key)).name).toBe(storedName);
    });

    it("should move a stored channel that holds the name when the current one differs", async () => {
      const name = uniqueName("cmd");
      const write: Record<string, number> = {};
      const stored = await client.channels.retrieve(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: 0,
          name,
          dataType: "int64",
        }),
      );
      const pickedName = uniqueName("picked");
      const picked = await client.channels.create({
        name: pickedName,
        dataType: "int64",
        virtual: true,
      });
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: picked.key,
        name,
        dataType: "float64",
        dataTypes: ["float32", "float64"],
      });
      expect((await client.channels.retrieve(key)).name).toBe(name);
      const [moved, kept] = await client.channels.retrieve([stored.key, picked.key]);
      expect([moved.name, kept.name]).toEqual([`${name}_2`, pickedName]);
    });

    it("should replace a deleted channel of the target with a new one", async () => {
      const name = uniqueName("cmd");
      const write: Record<string, number> = {};
      const old = await client.channels.retrieve(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: 0,
          name,
          dataType: "float64",
        }),
      );
      await client.channels.delete(old.key);
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: old.key,
        name,
        dataType: "float64",
        dataTypes: ["float32", "float64"],
      });
      expect(key).not.toBe(old.key);
      expect(write).toEqual({ "/cmd": key });
      expect((await client.channels.retrieve(key)).name).toBe(name);
    });

    it("should replace a deleted channel of a target that takes any data type", async () => {
      const name = uniqueName("cmd");
      const write: Record<string, number> = {};
      const old = await client.channels.retrieve(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: 0,
          name,
          dataType: "float64",
        }),
      );
      await client.channels.delete(old.key);
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: old.key,
        name,
        dataType: "float64",
      });
      expect(key).not.toBe(old.key);
      expect(write).toEqual({ "/cmd": key });
      expect((await client.channels.retrieve(key)).name).toBe(name);
    });

    it("should fall back to the stored channel when the current one was deleted", async () => {
      const current = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "float64",
        virtual: true,
      });
      const stored = await client.channels.create({
        name: uniqueName("cmd"),
        dataType: "float64",
        virtual: true,
      });
      await client.channels.delete(current.key);
      const write = { "/cmd": stored.key };
      expect(
        await Task.configureCommandChannel(client, write, {
          propertiesKey: "/cmd",
          channel: current.key,
          name: "unused",
          dataType: "float64",
          dataTypes: ["float32", "float64"],
        }),
      ).toBe(stored.key);
    });

    it("should create a virtual channel for a variable-density type", async () => {
      const write = {};
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/cmd",
        channel: 0,
        name: uniqueName("cmd"),
        dataType: "string",
      });
      const ch = await client.channels.retrieve(key);
      expect(ch.virtual).toBe(true);
      expect(ch.index).toBe(0);
    });
  });
});

describe("withNewChannels", () => {
  it("should create the channels and return the result of the deploy", async () => {
    const name = uniqueName("deploy");
    const key = await Task.withNewChannels(client, async (create) => {
      const [ch] = await create([{ name, dataType: "float32" }]);
      return ch.key;
    });
    const created = await client.channels.retrieve(key);
    expect([created.name, created.index, created.virtual]).toEqual([name, 0, false]);
  });

  it("should delete every channel that it created when the deploy fails", async () => {
    const [first, second] = [uniqueName("deploy"), uniqueName("deploy")];
    await expect(
      Task.withNewChannels(client, async (create) => {
        await create([{ name: first, dataType: "float32" }]);
        await create([{ name: second, dataType: "float32" }]);
        throw new Error("connection lost");
      }),
    ).rejects.toThrow("connection lost");
    expect(
      await client.channels.retrieve({ where: { name: { in: [first, second] } } }),
    ).toEqual([]);
  });

  it("should create nothing for an empty list", async () => {
    expect(
      await Task.withNewChannels(client, async (create) => await create([])),
    ).toEqual([]);
  });
});
