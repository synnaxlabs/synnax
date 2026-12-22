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
  createTestClient,
  createTestClientWithPolicy,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { array, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it, vi } from "vitest";

import { Task } from "@/platform/task";

const client = createTestClient();
const MISSING_KEY = 4294967295;

const createIndex = async (name: string) =>
  await client.channels.create({ name, dataType: "timestamp", isIndex: true });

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
    it("should create the index and a channel for each field", async () => {
      const prefix = uniqueName("src");
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [
        createField("f1", "/temperature"),
        createField("f2", "/label", "string"),
        createField("ts", "/ts", "timestamp"),
      ];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: prefix,
        indexKey: "ts",
      });
      const index = fields[2].channel;
      expect(await client.channels.retrieve(index)).toMatchObject({
        name: `${prefix}_ts`,
        isIndex: true,
      });
      const data = await client.channels.retrieve(fields[0].channel);
      expect(data.name).toBe(`${prefix}_temperature`);
      expect(data.index).toBe(index);
      expect((await client.channels.retrieve(fields[1].channel)).virtual).toBe(true);
      expect(read.src.channels).toEqual({
        "/temperature": fields[0].channel,
        "/label": fields[1].channel,
        "/ts": index,
      });
    });

    it.each([
      { source: "a ts index field", pointer: "/ts", indexKey: "f2", name: "ts" },
      { source: "a time index field", pointer: "/time", indexKey: "f2", name: "time" },
      { source: "arrival time", pointer: "/ts", indexKey: "", name: "time" },
    ])(
      "should name a new index for $source after it",
      async ({ pointer, indexKey, name }) => {
        const prefix = uniqueName("src");
        const fields = [
          createField("f1", "/temperature"),
          createField("f2", pointer, indexKey === "" ? "float64" : "timestamp"),
        ];
        await configure({ fields, namePrefix: prefix, indexKey });
        const { index } = await client.channels.retrieve(fields[0].channel);
        expect((await client.channels.retrieve(index)).name).toBe(`${prefix}_${name}`);
      },
    );

    it("should number a new index whose name a field takes", async () => {
      const prefix = uniqueName("src");
      const fields = [createField("f1", "/time")];
      await configure({ fields, namePrefix: prefix, indexKey: "" });
      const data = await client.channels.retrieve(fields[0].channel);
      expect(data.name).toBe(`${prefix}_time`);
      expect((await client.channels.retrieve(data.index)).name).toBe(
        `${prefix}_time_2`,
      );
    });

    it("should number a new channel whose name the Core holds", async () => {
      const prefix = uniqueName("src");
      await createIndex(`${prefix}_temperature`);
      await createIndex(`${prefix}_temperature_2`);
      const fields = [createField("f1", "/temperature")];
      await configure({ fields, namePrefix: prefix, indexKey: "" });
      const data = await client.channels.retrieve(fields[0].channel);
      expect(data.name).toBe(`${prefix}_temperature_3`);
      expect((await client.channels.retrieve(data.index)).name).toBe(`${prefix}_time`);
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
          indexKey: "",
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
          indexKey: "",
        });
        return await client.channels.retrieve(fields[0].channel);
      };

      it("should move a replaced channel to a numbered name and keep the plain name", async () => {
        const prefix = uniqueName("src");
        const old = await createIndex(`${prefix}_mode`);
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(`${prefix}_mode_2`);
      });

      it("should leave a replaced channel that the user renamed", async () => {
        const prefix = uniqueName("src");
        const old = await createIndex(uniqueName("custom"));
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(old.name);
      });

      it("should number the new channel when another channel holds its name", async () => {
        const prefix = uniqueName("src");
        const other = await createIndex(`${prefix}_mode`);
        const old = await createIndex(uniqueName("custom"));
        expect((await replace(prefix, old.key)).name).toBe(`${prefix}_mode_2`);
        expect((await client.channels.retrieve(other.key)).name).toBe(`${prefix}_mode`);
        expect((await client.channels.retrieve(old.key)).name).toBe(old.name);
      });
    });

    it("should create the index and the channels of a source that the device does not store", async () => {
      const prefix = uniqueName("src");
      const fields = [
        createField("f1", "/temperature"),
        createField("ts", "/ts", "timestamp"),
      ];
      await configure({
        fields,
        namePrefix: prefix,
        indexKey: "ts",
      });
      const index = await client.channels.retrieve(fields[1].channel);
      expect(index).toMatchObject({ name: `${prefix}_ts`, isIndex: true });
      const data = await client.channels.retrieve(fields[0].channel);
      expect(data).toMatchObject({ name: `${prefix}_temperature`, index: index.key });
    });

    it("should keep the channel of the index field when the device stores no index", async () => {
      const prefix = uniqueName("src");
      const index = await createIndex(`${prefix}_time`);
      const fields = [
        createField("f1", "/temperature"),
        { ...createField("ts", "/ts", "timestamp"), channel: index.key },
      ];
      await configure({ fields, namePrefix: prefix, indexKey: "ts" });
      expect(fields[1].channel).toBe(index.key);
      expect((await client.channels.retrieve(fields[0].channel)).index).toBe(index.key);
    });

    it("should create an index when the channel of the index field is not one", async () => {
      const prefix = uniqueName("src");
      const time = await client.channels.create({
        name: `${prefix}_ts`,
        dataType: "timestamp",
        virtual: true,
      });
      const fields = [
        createField("f1", "/temperature"),
        { ...createField("ts", "/ts", "timestamp"), channel: time.key },
      ];
      await configure({ fields, namePrefix: prefix, indexKey: "ts" });
      const index = await client.channels.retrieve(fields[1].channel);
      expect(index.key).not.toBe(time.key);
      expect(index.isIndex).toBe(true);
      expect((await client.channels.retrieve(fields[0].channel)).index).toBe(index.key);
    });

    it("should create no channel or index for a disabled field", async () => {
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [{ ...createField("f1", "/temperature"), disabled: true }];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
      });
      expect(read).toEqual({});
      expect(fields[0].channel).toBe(0);
    });

    it("should keep a field channel that exists and reuse a stored one", async () => {
      const index = await createIndex(uniqueName("idx"));
      const own = await client.channels.create({
        name: uniqueName("own"),
        dataType: "float64",
        index: index.key,
      });
      const stored = await client.channels.create({
        name: uniqueName("stored"),
        dataType: "float64",
        index: index.key,
      });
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
        indexKey: "",
      });
      expect(read).toEqual({ src: { channels: { "/stored": stored.key } } });
      expect(fields[0].channel).toBe(own.key);
      expect(fields[1].channel).toBe(stored.key);
    });

    it("should take the index of a stored channel", async () => {
      const index = await createIndex(uniqueName("idx"));
      const stored = await client.channels.create({
        name: uniqueName("stored"),
        dataType: "float64",
        index: index.key,
      });
      const read: Record<string, Task.ReadChannelProps> = {
        src: { channels: { "/stored": stored.key } },
      };
      const fields = [createField("f1", "/new")];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
      });
      expect((await client.channels.retrieve(fields[0].channel)).index).toBe(index.key);
    });

    it("should take the index of a live field channel", async () => {
      const index = await createIndex(uniqueName("idx"));
      const own = await client.channels.create({
        name: uniqueName("own"),
        dataType: "float64",
        index: index.key,
      });
      const read: Record<string, Task.ReadChannelProps> = {
        src: { channels: {} },
      };
      const fields = [
        { ...createField("f1", "/own"), channel: own.key },
        createField("f2", "/new"),
      ];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
      });
      expect(read).toEqual({ src: { channels: { "/new": fields[1].channel } } });
      expect((await client.channels.retrieve(fields[1].channel)).index).toBe(index.key);
    });

    it("should leave the index alone when no field takes it or needs a new channel", async () => {
      const ownIndex = await createIndex(uniqueName("own_time"));
      const own = await client.channels.create({
        name: uniqueName("own"),
        dataType: "float64",
        index: ownIndex.key,
      });
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [{ ...createField("f1", "/own"), channel: own.key }];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
      });
      expect(read).toEqual({});
    });

    it("should skip the index when no field counts as indexed", async () => {
      const ownIndex = await createIndex(uniqueName("own_time"));
      const own = await client.channels.create({
        name: uniqueName("own"),
        dataType: "timestamp",
        index: ownIndex.key,
      });
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [{ ...createField("f1", "/ts", "timestamp"), channel: own.key }];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
        indexed: () => false,
      });
      expect(read).toEqual({});
    });
  });

  describe("a device that stores no index", () => {
    const createData = async (index: number, name = uniqueName("data")) =>
      await client.channels.create({ name, dataType: "float64", index });

    it("should store the channel of the time field under its pointer", async () => {
      const read: Record<string, Task.ReadChannelProps> = {};
      const fields = [createField("ts", "/ts", "timestamp")];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "ts",
      });
      expect(read.src.channels).toEqual({ "/ts": fields[0].channel });
    });

    it("should keep the channel of a message that reads only its time on a second deploy", async () => {
      const read: Record<string, Task.ReadChannelProps> = {};
      const prefix = uniqueName("src");
      const first = [createField("ts", "/ts", "timestamp")];
      await configure({
        stored: { read, key: "src" },
        fields: first,
        namePrefix: prefix,
        indexKey: "ts",
      });
      const second = [createField("ts", "/ts", "timestamp")];
      await configure({
        stored: { read, key: "src" },
        fields: second,
        namePrefix: prefix,
        indexKey: "ts",
      });
      expect(second[0].channel).toBe(first[0].channel);
    });

    it("should find the index from a stored channel", async () => {
      const index = await createIndex(uniqueName("idx"));
      const stored = await createData(index.key);
      const read = { src: { channels: { "/stored": stored.key } } };
      const fields = [createField("f1", "/new")];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "",
      });
      expect((await client.channels.retrieve(fields[0].channel)).index).toBe(index.key);
    });

    it("should prefer the index channel of the time field to an earlier field's index", async () => {
      const [other, own] = await Promise.all([
        createIndex(uniqueName("other")),
        createIndex(uniqueName("own")),
      ]);
      const data = await createData(other.key);
      const fields = [
        { ...createField("f1", "/data"), channel: data.key },
        createField("f2", "/new"),
        { ...createField("ts", "/ts", "timestamp"), channel: own.key },
      ];
      await configure({ fields, namePrefix: uniqueName("src"), indexKey: "ts" });
      expect(fields[2].channel).toBe(own.key);
      expect((await client.channels.retrieve(fields[1].channel)).index).toBe(own.key);
    });

    it("should reuse a stored virtual channel", async () => {
      const index = await createIndex(uniqueName("idx"));
      const virtual = await client.channels.create({
        name: uniqueName("label"),
        dataType: "string",
        virtual: true,
      });
      const read = {
        src: { channels: { "/ts": index.key, "/label": virtual.key } },
      };
      const fields = [
        createField("ts", "/ts", "timestamp"),
        createField("label", "/label", "string"),
      ];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "ts",
      });
      expect(fields.map(({ channel }) => channel)).toEqual([index.key, virtual.key]);
    });

    it("should not reuse a stored channel on another index than the message's", async () => {
      const [own, other] = await Promise.all([
        createIndex(uniqueName("own")),
        createIndex(uniqueName("other")),
      ]);
      const foreign = await createData(other.key);
      const read = { src: { channels: { "/ts": own.key, "/temp": foreign.key } } };
      const fields = [
        createField("ts", "/ts", "timestamp"),
        createField("temp", "/temp"),
      ];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: uniqueName("src"),
        indexKey: "ts",
      });
      expect(fields[0].channel).toBe(own.key);
      expect(fields[1].channel).not.toBe(foreign.key);
      expect((await client.channels.retrieve(fields[1].channel)).index).toBe(own.key);
      expect(read.src.channels["/temp"]).toBe(fields[1].channel);
    });

    it("should delete the new index of a message with no time field when its channels fail", async () => {
      const prefix = uniqueName("src");
      const stored = { read: {}, key: "src" };
      const original = client.channels.create.bind(client.channels);
      const create = vi
        .spyOn(client.channels, "create")
        .mockImplementation(async (channels, options) => {
          if (array.toArray(channels).some(({ name }) => name === `${prefix}_temp`))
            throw new Error("connection lost");
          return await original(channels, options);
        });
      await expect(
        configure({
          stored,
          fields: [createField("temp", "/temp")],
          namePrefix: prefix,
          indexKey: "",
        }),
      ).rejects.toThrow("connection lost");
      create.mockRestore();
      const fields = [createField("temp", "/temp")];
      await configure({ stored, fields, namePrefix: prefix, indexKey: "" });
      const { index } = await client.channels.retrieve(fields[0].channel);
      expect((await client.channels.retrieve(index)).name).toBe(`${prefix}_time`);
    });

    it("should number a new index when the channels of a message are gone", async () => {
      const prefix = uniqueName("src");
      const old = await createIndex(`${prefix}_time`);
      await client.write(TimeStamp.now(), { [old.key]: [TimeStamp.now()] });
      const read = { src: { channels: { "/temp": MISSING_KEY } } };
      const fields = [createField("temp", "/temp")];
      await configure({
        stored: { read, key: "src" },
        fields,
        namePrefix: prefix,
        indexKey: "",
      });
      const { index } = await client.channels.retrieve(fields[0].channel);
      expect(index).not.toBe(old.key);
      expect((await client.channels.retrieve(index)).name).toBe(`${prefix}_time_2`);
    });
  });

  describe("planReadChannels", () => {
    it("should plan the channels of a source without writing to the Core", async () => {
      const prefix = uniqueName("src");
      await createIndex(`${prefix}_temperature`);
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
          indexKey: "ts",
        }),
      );
      expect(plan).toEqual({
        props: { channels: {} },
        index: 0,
        newIndex: `${prefix}_ts`,
        indexField: "ts",
        channels: {},
        creates: [{ key: "f1", name: `${prefix}_temperature_2`, indexed: true }],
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
      const old = await createIndex(`${prefix}_mode`);
      const fields = [{ ...createField("f1", "/mode", "string"), replaces: old.key }];
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({ planner, fields, namePrefix: prefix, indexKey: "" }),
      );
      expect(plan.renames).toEqual([{ key: old.key, name: `${prefix}_mode_2` }]);
      expect(plan.creates).toEqual([
        { key: "f1", name: `${prefix}_mode`, indexed: false },
      ]);
      expect((await client.channels.retrieve(old.key)).name).toBe(`${prefix}_mode`);
    });
    it("should move the replaced channel of the index field off the name of the new index", async () => {
      const prefix = uniqueName("src");
      const old = await client.channels.create({
        name: `${prefix}_ts`,
        dataType: "string",
        virtual: true,
      });
      const fields = [
        createField("f1", "/temperature"),
        { ...createField("ts", "/ts", "timestamp"), replaces: old.key },
      ];
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({ planner, fields, namePrefix: prefix, indexKey: "ts" }),
      );
      expect(plan.renames).toEqual([{ key: old.key, name: `${prefix}_ts_2` }]);
      expect(plan.newIndex).toBe(`${prefix}_ts`);
    });

    it("should plan a new channel for a field whose channel is gone", async () => {
      const prefix = uniqueName("src");
      const plan = await Task.planChannels(client, (planner) =>
        Task.planReadChannels({
          planner,
          fields: [{ ...createField("v", "/v", "string"), channel: MISSING_KEY }],
          namePrefix: prefix,
          indexKey: "",
        }),
      );
      expect(plan.channels).toEqual({});
      expect(plan.creates).toEqual([{ key: "v", name: `${prefix}_v`, indexed: false }]);
    });

    it("should number a name that an earlier plan of the same planner claims", async () => {
      const name = uniqueName("temperature");
      const plans = await Task.planChannels(client, (planner) =>
        ["a", "b"].map((source) =>
          Task.planReadChannels({
            planner,
            fields: [{ ...createField("f1", "/temperature"), name }],
            namePrefix: source,
            indexKey: "",
          }),
        ),
      );
      expect(plans.map(({ creates }) => creates)).toEqual([
        [{ key: "f1", name, indexed: true }],
        [{ key: "f1", name: `${name}_2`, indexed: true }],
      ]);
    });
  });

  describe("a read source whose channels a failed deploy left", () => {
    const deploy = async (namePrefix: string, indexKey: string) => {
      const fields = [createField("ts", "/ts", "timestamp"), createField("v", "/v")];
      const used = indexKey === "" ? fields.slice(1) : fields;
      await configure({ fields: used, namePrefix, indexKey });
      return used.map((f) => f.channel);
    };

    it.each([
      ["an index field", "ts"],
      ["an index of arrival times", ""],
    ])("should take them back with %s", async (_, indexKey) => {
      const prefix = uniqueName("src");
      const left = await deploy(prefix, indexKey);
      expect(await deploy(prefix, indexKey)).toEqual(left);
    });

    it("should take back channels with numbered names", async () => {
      const prefix = uniqueName("src");
      await client.channels.create([
        { name: `${prefix}_v`, dataType: "float64", virtual: true },
        { name: `${prefix}_time`, dataType: "float64", virtual: true },
      ]);
      const left = await deploy(prefix, "");
      expect((await client.channels.retrieve(left[0])).name).toBe(`${prefix}_v_2`);
      expect(await deploy(prefix, "")).toEqual(left);
    });

    it("should leave the channels of a source that holds samples", async () => {
      const prefix = uniqueName("src");
      const [index, live] = await deploy(prefix, "ts");
      const now = TimeStamp.now();
      await client.write(now, { [index]: [now], [live]: [1] });
      const next = await deploy(prefix, "ts");
      const names = (await client.channels.retrieve(next)).map(({ name }) => name);
      expect(names.sort()).toEqual([`${prefix}_ts_2`, `${prefix}_v_2`]);
    });

    it("should leave the channels when a record uses one", async () => {
      const prefix = uniqueName("src");
      const [index, live] = await deploy(prefix, "ts");
      const proj = await client.projects.create({ name: uniqueName("project") });
      await client.schematics.create({
        project: proj.key,
        name: uniqueName("schematic"),
        nodes: [
          {
            key: "readout",
            position: { x: 0, y: 0 },
            config: { variant: "readout", channel: live },
          },
        ],
      });
      const next = await deploy(prefix, "ts");
      expect(next).not.toContain(index);
      expect(next).not.toContain(live);
    });
  });

  describe("planChannels", () => {
    it("should retrieve channels at most 3 times for a task with many sources", async () => {
      const prefix = uniqueName("src");
      const takenIndex = await createIndex(`${prefix}_taken_index`);
      const taken = await client.channels.create({
        name: `${prefix}_s0_v`,
        dataType: "float64",
        index: takenIndex.key,
      });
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
          sources.map((s) => Task.planReadChannels({ ...s, planner, indexKey: "" })),
        );
        expect(requestsTo(send, "/channel/retrieve")).toHaveLength(3);
        expect(plans[0].creates).toEqual([
          { key: "v", name: `${prefix}_s0_v_2`, indexed: true },
        ]);
        expect(plans[1].creates).toEqual([]);
        expect(plans[1].channels).toEqual({ v: taken.key });
        expect(plans[19].creates).toEqual([
          { key: "v", name: `${prefix}_s19_v`, indexed: true },
        ]);
      } finally {
        await fresh.close();
      }
    });

    it("should load the index of each channel that a plan reads", async () => {
      const index = await createIndex(uniqueName("index"));
      const data = await client.channels.create({
        name: uniqueName("data"),
        dataType: "float64",
        index: index.key,
      });
      const planned = await Task.planChannels(client, (planner) =>
        planner.retrieve(planner.retrieve(data.key)?.index ?? 0),
      );
      expect(planned?.key).toBe(index.key);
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

  describe("retrieveSharedIndex", () => {
    const createOn = async (index: channel.Key) =>
      await client.channels.create({
        name: uniqueName("data"),
        dataType: "float64",
        index,
      });
    const shared = async (keys: channel.Key[], name: string) =>
      await Task.planChannels(client, (planner) =>
        Task.retrieveSharedIndex(
          planner,
          keys.map((key) => planner.retrieve(key)),
          name,
        ),
      );

    it("should give the index of the mapped channels", async () => {
      const index = await createIndex(uniqueName("index"));
      const data = await createOn(index.key);
      expect(await shared([0, data.key], uniqueName("other"))).toBe(index.key);
    });

    it("should give the index with the form's own name over an earlier one", async () => {
      const first = await createIndex(uniqueName("first"));
      const own = await createIndex(uniqueName("own"));
      const keys = [(await createOn(first.key)).key, (await createOn(own.key)).key];
      expect(await shared(keys, own.name)).toBe(own.key);
    });

    it("should give the first index in port order when none has the name", async () => {
      const first = await createIndex(uniqueName("first"));
      const second = await createIndex(uniqueName("second"));
      const keys = [(await createOn(first.key)).key, (await createOn(second.key)).key];
      expect(await shared(keys, uniqueName("other"))).toBe(first.key);
    });

    it("should skip a virtual channel and a channel that is gone", async () => {
      const virtual = await client.channels.create({
        name: uniqueName("virtual"),
        dataType: "float64",
        virtual: true,
      });
      const gone = await createOn((await createIndex(uniqueName("gone"))).key);
      await client.channels.delete(gone.key);
      expect(await shared([virtual.key, gone.key], uniqueName("other"))).toBe(0);
    });

    it("should not take an index by its name", async () => {
      const index = await createIndex(uniqueName("index"));
      expect(await shared([], index.name)).toBe(0);
    });
  });

  describe("createIndexes", () => {
    it("should take an unused index by its name and create the others", async () => {
      const left = await createIndex(uniqueName("index"));
      const name = uniqueName("index");
      const created: channel.Key[] = [];
      const keys = await Task.createIndexes(client, [name, left.name], created);
      expect(keys[1]).toBe(left.key);
      expect(created).toEqual([keys[0]]);
      expect((await client.channels.retrieve(keys[0])).name).toBe(name);
    });

    it("should not take an index that holds samples", async () => {
      const live = await createIndex(uniqueName("index"));
      await client.write(TimeStamp.now(), { [live.key]: [TimeStamp.now()] });
      const created: channel.Key[] = [];
      await expect(Task.createIndexes(client, [live.name], created)).rejects.toThrow(
        "already exists",
      );
      expect(created).toEqual([]);
    });

    it("should not take an index that a schematic reads", async () => {
      const used = await createIndex(uniqueName("index"));
      const proj = await client.projects.create({ name: uniqueName("project") });
      await client.schematics.create({
        project: proj.key,
        name: uniqueName("schematic"),
        nodes: [
          {
            key: "readout",
            position: { x: 0, y: 0 },
            config: { variant: "readout", channel: used.key },
          },
        ],
      });
      await expect(Task.createIndexes(client, [used.name], [])).rejects.toThrow(
        "already exists",
      );
    });

    it("should not take an index in a folder", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const foldered = await client.channels.create({
        name: uniqueName("index"),
        dataType: "timestamp",
        isIndex: true,
        group: folder.key,
      });
      const [key] = await Task.createIndexes(client, [foldered.name], []);
      expect(key).not.toBe(foldered.key);
    });
  });

  describe("createChannels", () => {
    it("should take a channel that a failed deploy left on the index", async () => {
      const index = await createIndex(uniqueName("index"));
      const spec = { dataType: "float32", index: index.key };
      const left = await client.channels.create({ name: uniqueName("data"), ...spec });
      const name = uniqueName("data");
      const created: channel.Key[] = [];
      const keys = await Task.createChannels(
        client,
        [
          { name, ...spec },
          { name: left.name, ...spec },
        ],
        created,
      );
      expect(keys[1]).toBe(left.key);
      expect(created).toEqual([keys[0]]);
      expect((await client.channels.retrieve(keys[0])).name).toBe(name);
    });

    it.each([
      ["another data type", { dataType: "float64" }],
      ["samples", {}],
    ])("should not take a channel with %s", async (_, override) => {
      const index = await createIndex(uniqueName("index"));
      const spec = { name: uniqueName("data"), dataType: "float32", index: index.key };
      const live = await client.channels.create({ ...spec, ...override });
      const now = TimeStamp.now();
      await client.write(now, { [index.key]: [now], [live.key]: [1] });
      await expect(Task.createChannels(client, [spec])).rejects.toThrow(
        "already exists",
      );
    });
  });

  describe("withSharedIndex", () => {
    const exists = async (key: channel.Key) =>
      (await client.channels.retrieve({ where: { key: { in: [key] } } })).length > 0;

    it("should create the index with the name on the first call", async () => {
      const name = uniqueName("index");
      const [first, second] = await Task.withSharedIndex(
        client,
        { found: 0, name, names: [] },
        async (index) => [await index(), await index()],
      );
      expect(second).toBe(first);
      const created = await client.channels.retrieve(first);
      expect(created.name).toBe(name);
      expect(created.isIndex).toBe(true);
    });

    it("should give the found index and create none", async () => {
      const found = await createIndex(uniqueName("index"));
      const name = uniqueName("index");
      const key = await Task.withSharedIndex(
        client,
        { found: found.key, name, names: [] },
        async (index) => await index(),
      );
      expect(key).toBe(found.key);
      expect(await client.channels.retrieve({ name: [name] })).toEqual([]);
    });

    it("should create no index when the deploy does not ask for one", async () => {
      const name = uniqueName("index");
      await Task.withSharedIndex(client, { found: 0, name, names: [] }, async () => {});
      expect(await client.channels.retrieve({ name: [name] })).toEqual([]);
    });

    it("should delete the new index with the channels the failed deploy made on it", async () => {
      const name = uniqueName("index");
      const made = uniqueName("data");
      const other = await createIndex(uniqueName("index"));
      const elsewhere = await client.channels.create({
        name: uniqueName("data"),
        dataType: "float32",
        index: other.key,
      });
      let index: channel.Key = 0;
      let created: channel.Key = 0;
      await expect(
        Task.withSharedIndex(
          client,
          { found: 0, name, names: [made, elsewhere.name] },
          async (shared) => {
            index = await shared();
            ({ key: created } = await client.channels.create({
              name: made,
              dataType: "float32",
              index,
            }));
            throw new Error("the device write was refused");
          },
        ),
      ).rejects.toThrow("the device write was refused");
      expect(await exists(index)).toBe(false);
      expect(await exists(created)).toBe(false);
      expect(await exists(elsewhere.key)).toBe(true);
      expect(await exists(other.key)).toBe(true);
    });

    it("should keep the found index when the deploy fails", async () => {
      const found = await createIndex(uniqueName("index"));
      const made = await client.channels.create({
        name: uniqueName("data"),
        dataType: "float32",
        index: found.key,
      });
      await expect(
        Task.withSharedIndex(
          client,
          { found: found.key, name: uniqueName("index"), names: [made.name] },
          async (index) => {
            await index();
            throw new Error("the device write was refused");
          },
        ),
      ).rejects.toThrow("the device write was refused");
      expect(await exists(found.key)).toBe(true);
      expect(await exists(made.key)).toBe(true);
    });

    it("should name the index and keep the channel that holds its name", async () => {
      const taken = await createIndex(uniqueName("index"));
      await client.write(TimeStamp.now(), { [taken.key]: [TimeStamp.now()] });
      await expect(
        Task.withSharedIndex(
          client,
          { found: 0, name: taken.name, names: [] },
          async (index) => await index(),
        ),
      ).rejects.toThrow(
        `A channel named ${taken.name} already exists. Rename or delete it`,
      );
      expect(await client.channels.retrieve({ name: [taken.name] })).toEqual([
        expect.objectContaining({ key: taken.key }),
      ]);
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

    it("should put a new command channel on the index that a failed deploy left", async () => {
      const name = uniqueName("cmd");
      const left = await createIndex(`${name}_time`);
      const key = await Task.configureCommandChannel(
        client,
        {},
        { propertiesKey: "/a", channel: 0, name, dataType: "float64" },
      );
      const cmd = await client.channels.retrieve(key);
      expect(cmd.name).toBe(name);
      expect(cmd.index).toBe(left.key);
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
      const ch = await client.channels.retrieve(key);
      expect(ch.name).toBe(name);
      expect((await client.channels.retrieve(ch.index)).name).toBe(`${name}_time`);
    });

    it("should give a new channel the first free number when another target holds its name", async () => {
      const name = uniqueName("cmd");
      const write: Record<string, number> = {};
      const held = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/a",
        channel: 0,
        name,
        dataType: "float64",
      });
      const key = await Task.configureCommandChannel(client, write, {
        propertiesKey: "/b",
        channel: 0,
        name,
        dataType: "float64",
      });
      expect(key).not.toBe(held);
      expect(write).toEqual({ "/a": held, "/b": key });
      const ch = await client.channels.retrieve(key);
      expect(ch.name).toBe(`${name}_2`);
      expect((await client.channels.retrieve(ch.index)).name).toBe(`${name}_2_time`);
    });

    it("should take the channel and index that a failed deploy left under its name", async () => {
      const name = uniqueName("cmd");
      const spec = { propertiesKey: "/a", channel: 0, name, dataType: "float64" };
      const left = await Task.configureCommandChannel(client, {}, spec);
      const write: Record<string, number> = {};
      expect(await Task.configureCommandChannel(client, write, spec)).toBe(left);
      expect(write).toEqual({ "/a": left });
    });

    it.each([
      ["with another data type", "uint8", false],
      ["whose index holds samples", "float64", true],
    ])("should number the name of a left channel %s", async (_, dataType, samples) => {
      const name = uniqueName("cmd");
      const spec = { propertiesKey: "/a", channel: 0, name, dataType: "float64" };
      const held = await Task.configureCommandChannel(client, {}, spec);
      const { index } = await client.channels.retrieve(held);
      if (samples) await client.write(TimeStamp.now(), { [index]: [TimeStamp.now()] });
      const key = await Task.configureCommandChannel(client, {}, { ...spec, dataType });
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
      const [moved, movedIndex] = await client.channels.retrieve([old.key, old.index]);
      expect([moved.name, movedIndex.name]).toEqual([`${name}_2`, `${name}_2_time`]);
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
      const [moved, movedIndex, kept] = await client.channels.retrieve([
        stored.key,
        stored.index,
        picked.key,
      ]);
      expect([moved.name, movedIndex.name, kept.name]).toEqual([
        `${name}_2`,
        `${name}_2_time`,
        pickedName,
      ]);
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
      await client.channels.delete(old.index);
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
      await client.channels.delete([old.key, old.index]);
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
