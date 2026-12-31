// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { REQUEST_SIZE_LIMIT, RequestTooLarge } from "@synnaxlabs/freighter";
import { DataType, id, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { group } from "@/group";
import { impact } from "@/impact";
import {
  AccessDeniedError,
  GlobalLinkError,
  NotFoundError,
  PlanChangedError,
  TooLargeError,
  ValidationError,
} from "@/index";
import { project } from "@/project";
import type { query } from "@/query";
import { status } from "@/status";
import { task } from "@/task";
import {
  createTestClient,
  createTestClientWithPolicy,
  holdChanges,
  newStoredChannel,
  waitForCacheCurrent,
} from "@/testutil";

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: id.create(),
    leaseholder: 1,
    virtual: true,
    dataType: DataType.FLOAT32,
  });

/** Creates a status that ch owns, which goes with ch. */
const createStatus = async (ch: channel.Key): Promise<status.Status> =>
  await client.statuses.set({
    key: id.create(),
    name: uniqueName("alarm"),
    variant: "warning",
    message: "Near its limit",
    time: TimeStamp.now(),
    owner: channel.resourceID(ch),
  });

const createReadTask = async (ch: channel.Key): Promise<task.Task> => {
  const rack = await client.racks.create({ name: id.create() });
  const device = await client.modbus.servers.create({
    rack: rack.key,
    name: uniqueName("plc"),
    connection: { transport: "tcp", address: { host: "127.0.0.1" } },
  });
  return await rack.createTask({
    name: id.create(),
    type: "modbus_read",
    config: {
      device: device.key,
      channels: [{ type: "coil", key: "coil", channel: ch }],
    },
  });
};

const deleteOf = (...keys: channel.Key[]): impact.Change => impact.deleteChannels(keys);

describe("impact", () => {
  it("should plan a delete and apply it with the plan's token", async () => {
    const ch = await createChannel();
    const owned = await createStatus(ch.key);
    const plan = await client.impact.plan(deleteOf(ch.key));
    expect(plan.entries).toEqual([
      {
        record: status.resourceID(owned.key),
        effect: "cascade",
        choices: [],
        notes: [],
      },
    ]);
    const applied = await client.impact.apply(deleteOf(ch.key), {
      token: plan.token,
    });
    expect(applied.entries).toEqual(plan.entries);
    await expect(client.channels.retrieve(ch.key)).rejects.toThrow(NotFoundError);
  });

  it("should apply a delete with no token and return its records", async () => {
    const ch = await createChannel();
    await createStatus(ch.key);
    const applied = await client.impact.apply(deleteOf(ch.key));
    expect(applied.records).toEqual([channel.resourceID(ch.key)]);
    expect(applied.entries).toEqual([]);
    await expect(client.channels.retrieve(ch.key)).rejects.toThrow(NotFoundError);
  });

  it("should refuse a stale token with the plan as it is now", async () => {
    const ch = await createChannel();
    const stale = await client.impact.plan(deleteOf(ch.key));
    const owned = await createStatus(ch.key);
    const err = await client.impact
      .apply(deleteOf(ch.key), { token: stale.token })
      .catch((e: unknown) => e);
    expect(err).toSatisfy(PlanChangedError.matches);
    const now = impact.planOf(err as PlanChangedError);
    expect(now.entries).toEqual([
      {
        record: status.resourceID(owned.key),
        effect: "cascade",
        choices: [],
        notes: [],
      },
    ]);
    expect(now.token).not.toEqual(stale.token);
    expect((await client.channels.retrieve(ch.key)).key).toEqual(ch.key);
  });

  it("should delete a task that a pick names with the channel", async () => {
    const ch = await createChannel();
    const tsk = await createReadTask(ch.key);
    const { entries } = await client.impact.plan(deleteOf(ch.key));
    const picks = entries.map(({ record }) => ({ record, effect: "delete" as const }));
    expect(picks).toEqual([{ record: task.resourceID(tsk.key), effect: "delete" }]);
    const plan = await client.impact.plan(deleteOf(ch.key), { picks });
    await client.impact.apply(deleteOf(ch.key), { token: plan.token, picks });
    await expect(client.tasks.retrieve({ key: tsk.key })).rejects.toThrow(
      NotFoundError,
    );
    await expect(client.channels.retrieve(ch.key)).rejects.toThrow(NotFoundError);
  });

  it("should drop a task that a pick deletes before the stream does", async () => {
    const ch = await createChannel();
    const tsk = await createReadTask(ch.key);
    const viewer = createTestClient();
    const { engage: hold } = holdChanges(viewer);
    await waitForCacheCurrent(viewer);
    await viewer.tasks.retrieve({ key: tsk.key });
    hold();
    await viewer.impact.apply(deleteOf(ch.key), {
      picks: [{ record: task.resourceID(tsk.key), effect: "delete" }],
    });
    await expect(viewer.tasks.retrieve({ key: tsk.key })).rejects.toThrow(
      NotFoundError,
    );
  });

  it("should keep a task that a pick deletes when the plan does not hold it", async () => {
    const ch = await createChannel();
    const tsk = await createReadTask((await createChannel()).key);
    const viewer = createTestClient();
    await waitForCacheCurrent(viewer);
    await viewer.tasks.retrieve({ key: tsk.key });
    const applied = await viewer.impact.apply(deleteOf(ch.key), {
      picks: [{ record: task.resourceID(tsk.key), effect: "delete" }],
    });
    expect(applied.entries).toEqual([]);
    const nameOf = async () => (await viewer.tasks.retrieve({ key: tsk.key })).name;
    expect(await nameOf()).toEqual(tsk.name);
    const name = id.create();
    await client.tasks.rename(tsk.key, name);
    await expect.poll(nameOf).toEqual(name);
  });

  it("should refuse a plan that holds a record that the caller cannot retrieve", async () => {
    const ch = await createChannel();
    const t = await createReadTask(ch.key);
    const userClient = await createTestClientWithPolicy(client, {
      name: "impact",
      objects: [channel.resourceID(ch.key)],
      actions: ["retrieve", "delete"],
    });
    const refused = (e: unknown): boolean =>
      AccessDeniedError.matches(e) && !(e as Error).message.includes(t.key);
    await expect(userClient.impact.plan(deleteOf(ch.key))).rejects.toSatisfy(refused);
    await expect(
      userClient.impact.apply(deleteOf(ch.key), {
        picks: [{ record: task.resourceID(t.key), effect: "delete" }],
      }),
    ).rejects.toSatisfy(refused);
    expect((await client.channels.retrieve(ch.key)).key).toBe(ch.key);
  });

  describe("folder delete", () => {
    const createFolder = async (): Promise<group.Group> =>
      await client.groups.create({ name: id.create(), scope: "channel" });

    it("should plan and apply the delete of an empty channel folder", async () => {
      const g = await createFolder();
      const change = impact.deleteGroups([g.key]);
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([group.resourceID(g.key)]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect(client.impact.plan(change)).rejects.toThrow(NotFoundError);
    });

    it("should ungroup a channel folder, moving its channel out", async () => {
      const g = await createFolder();
      const ch = await client.channels.create({
        name: id.create(),
        dataType: "timestamp",
        group: g.key,
      });
      const change = impact.ungroupGroups([g.key]);
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([group.resourceID(g.key)]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect
        .poll(async () => (await client.channels.retrieve(ch.key)).group)
        .toBeUndefined();
      await expect(client.impact.plan(change)).rejects.toThrow(NotFoundError);
    });

    it("should move a channel into a channel folder", async () => {
      const g = await createFolder();
      const ch = await newStoredChannel(client);
      const change = impact.moveChannels([ch.key], g.key);
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([
        channel.resourceID(ch.key),
        group.resourceID(g.key),
      ]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect
        .poll(async () => (await client.channels.retrieve(ch.key)).group)
        .toEqual(g.key);
    });

    it("should change the handle of a channel", async () => {
      const ch = await newStoredChannel(client);
      const handle = id.create();
      const change = impact.editChannel(ch.key, { handle });
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([channel.resourceID(ch.key)]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect
        .poll(async () => (await client.channels.retrieve(ch.key)).handle)
        .toEqual(handle);
    });

    it("should tell the handle that a new channel name gives, and store both", async () => {
      const ch = await newStoredChannel(client);
      const suffix = id.create();
      const name = `Inlet ${suffix}`;
      const handle = `inlet_${suffix}`.toLowerCase();
      const change = impact.editChannel(ch.key, { name });
      const planned = await client.impact.plan(change);
      expect(planned.follow).toEqual({ handle, stays: false });
      await client.impact.apply(change, { token: planned.token });
      await expect
        .poll(async () => await client.channels.retrieve(ch.key))
        .toMatchObject({ name, handle });
    });

    it("should tell the holder of the handle that a new channel name gives", async () => {
      const ch = await newStoredChannel(client);
      const holder = await newStoredChannel(client);
      const change = impact.editChannel(ch.key, { name: holder.name });
      const { follow, token } = await client.impact.plan(change);
      expect(follow).toEqual({
        handle: holder.handle,
        stays: true,
        holder: channel.resourceID(holder.key),
      });
      await client.impact.apply(change, { token });
      await expect
        .poll(async () => await client.channels.retrieve(ch.key))
        .toMatchObject({ name: holder.name, handle: ch.handle });
    });

    it("should tell of no handle for a channel whose handle a person set", async () => {
      const { key } = await client.channels.create({
        name: "Inlet pressure",
        handle: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const change = impact.editChannel(key, { name: "Outlet pressure" });
      expect((await client.impact.plan(change)).follow).toBeUndefined();
    });

    it("should refuse the token of a change to another channel handle", async () => {
      const ch = await newStoredChannel(client);
      const planned = await client.impact.plan(
        impact.editChannel(ch.key, { handle: id.create() }),
      );
      await expect(
        client.impact.apply(impact.editChannel(ch.key, { handle: id.create() }), {
          token: planned.token,
        }),
      ).rejects.toThrow(PlanChangedError);
    });

    it("should edit the expression of a calculation that names a channel with a new handle", async () => {
      const source = await createChannel();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.handle} * 2`,
      });
      const handle = id.create();
      const change = impact.editChannel(source.key, { handle });
      const planned = await client.impact.plan(change);
      expect(planned.entries).toEqual([
        {
          record: { type: "calculation", key: calc.key },
          effect: "update_text",
          choices: [],
          notes: [],
        },
      ]);
      await client.impact.apply(change, { token: planned.token });
      await expect
        .poll(
          async () =>
            (await client.calculations.retrieve({ key: calc.key })).expression,
        )
        .toEqual(`return ${handle} * 2`);
    });

    it("should change the handle of a channel folder", async () => {
      const g = await createFolder();
      const handle = id.create().toLowerCase();
      const change = impact.editGroup(g.key, { handle });
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([group.resourceID(g.key)]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect
        .poll(async () => (await client.groups.retrieve({ key: g.key })).handle)
        .toEqual(handle);
    });

    it("should tell the handle that a new channel folder name gives", async () => {
      const g = await createFolder();
      const suffix = id.create();
      const name = `Stand ${suffix}`;
      const handle = `stand_${suffix}`.toLowerCase();
      const change = impact.editGroup(g.key, { name });
      const planned = await client.impact.plan(change);
      expect(planned.follow).toEqual({ handle, stays: false });
      await client.impact.apply(change, { token: planned.token });
      await expect
        .poll(async () => await client.groups.retrieve({ key: g.key }))
        .toMatchObject({ name, handle });
    });

    it("should move a channel folder into a channel folder", async () => {
      const parent = await createFolder();
      const g = await createFolder();
      const change = impact.moveGroups([g.key], parent.key);
      const planned = await client.impact.plan(change);
      expect(planned.records).toEqual([
        group.resourceID(g.key),
        group.resourceID(parent.key),
      ]);
      expect(planned.entries).toEqual([]);
      const applied = await client.impact.apply(change, { token: planned.token });
      expect(applied).toEqual(planned);
      await expect
        .poll(async () => (await client.groups.retrieve({ key: g.key })).parent)
        .toEqual(group.resourceID(parent.key));
    });

    it("should move a channel and a folder to a project and back to Global", async () => {
      const { key: proj } = await client.projects.create({ name: id.create() });
      const g = await createFolder();
      const top = await createChannel();
      for (const to of [proj, undefined]) {
        const change = impact.moveToTier({
          channels: [top.key],
          groups: [g.key],
          project: to,
        });
        const planned = await client.impact.plan(change);
        expect(planned.records).toEqual([
          channel.resourceID(top.key),
          group.resourceID(g.key),
        ]);
        expect(planned.entries).toEqual([]);
        await expect(
          client.impact.apply(change, { token: planned.token }),
        ).resolves.toEqual(planned);
        const read = createTestClient();
        expect((await read.channels.retrieve(top.key)).project).toEqual(to);
        expect((await read.groups.retrieve({ key: g.key })).parent).toEqual(
          to == null ? undefined : project.resourceID(to),
        );
      }
    });

    it("should refuse a move that takes a channel away from its calculation", async () => {
      const source = await createChannel();
      await client.calculations.create({
        name: id.create(),
        expression: `return ${source.handle} * 2`,
      });
      const { key: proj } = await client.projects.create({ name: id.create() });
      const err = await client.impact
        .apply(impact.moveToTier({ channels: [source.key], project: proj }))
        .catch((e: unknown) => e);
      expect(GlobalLinkError.matches(err)).toBe(true);
      expect((err as Error).message).toContain(source.handle);
      const read = await createTestClient().channels.retrieve(source.key);
      expect(read.project).toBeUndefined();
    });

    it("should refuse the token of a change to another folder handle", async () => {
      const g = await createFolder();
      const planned = await client.impact.plan(
        impact.editGroup(g.key, { handle: id.create().toLowerCase() }),
      );
      await expect(
        client.impact.apply(
          impact.editGroup(g.key, { handle: id.create().toLowerCase() }),
          {
            token: planned.token,
          },
        ),
      ).rejects.toThrow(PlanChangedError);
    });

    it("should refuse a pick on a folder delete", async () => {
      const g = await createFolder();
      await expect(
        client.impact.plan(impact.deleteGroups([g.key]), {
          picks: [{ record: channel.resourceID(1), effect: "delete" }],
        }),
      ).rejects.toThrow(ValidationError);
    });
  });

  describe("import", () => {
    const logText = (keys: channel.Key[], padding: string = ""): string =>
      `{${padding}"version":2,"type":"log","name":"${id.create()}","channels":${JSON.stringify(
        keys.map((key) => ({ channel: key })),
      )}}`;
    const logFile = (...keys: channel.Key[]): Uint8Array<ArrayBuffer> =>
      new TextEncoder().encode(logText(keys));

    it("should plan the raw keys of a file and import it with the plan's picks", async () => {
      const kept = await createChannel();
      const dropped = await createChannel();
      const proj = await client.projects.create({ name: id.create() });
      const change = impact.importFile(logFile(kept.key, dropped.key), {
        filename: "Pressures.json",
        parent: project.resourceID(proj.key),
      });
      const picks: impact.Pick[] = [
        { record: channel.resourceID(dropped.key), effect: "drop" },
      ];
      const plan = await client.impact.plan(change, { picks });
      expect(plan.entries).toHaveLength(2);
      expect(plan.entries).toContainEqual({
        record: channel.resourceID(kept.key),
        effect: "keep",
        choices: ["keep", "drop"],
        default: "keep",
        path: kept.handle,
        notes: [],
      });
      expect(plan.entries).toContainEqual({
        record: channel.resourceID(dropped.key),
        effect: "drop",
        choices: ["keep", "drop"],
        default: "keep",
        path: dropped.handle,
        notes: [],
      });
      const applied = await client.impact.apply(change, { token: plan.token, picks });
      expect(applied.entries).toEqual(plan.entries);
      expect(applied.records).toHaveLength(1);
      const imported = await client.logs.retrieve({ key: applied.records[0].key });
      expect(imported.channels.map(({ channel }) => channel)).toEqual([kept.key]);
    });

    it.each([
      ["refuse a taken name", {}],
      ["number a taken name with renameIfTaken", { renameIfTaken: true }],
    ])("should %s", async (_, opts: query.NameOptions) => {
      const proj = await client.projects.create({ name: id.create() });
      const change = impact.importFile(logFile(), {
        filename: "Pressures.json",
        parent: project.resourceID(proj.key),
        ...opts,
      });
      const [first] = (await client.impact.apply(change)).records;
      const { name } = await client.logs.retrieve({ key: first.key });
      const again = client.impact.apply(change);
      if (opts.renameIfTaken !== true) {
        await expect(again).rejects.toThrow(`a log named ${name} already exists`);
        return;
      }
      const [second] = (await again).records;
      expect((await client.logs.retrieve({ key: second.key })).name).toBe(
        `${name} (1)`,
      );
    });

    it("should send a Blob file again for each request", async () => {
      const kept = await createChannel();
      const proj = await client.projects.create({ name: id.create() });
      const change = impact.importFile(
        new Blob([logText([kept.key])], { type: "application/json" }),
        { filename: "Pressures.json", parent: project.resourceID(proj.key) },
      );
      const plan = await client.impact.plan(change);
      expect(plan.entries.map(({ record }) => record)).toEqual([
        channel.resourceID(kept.key),
      ]);
      const applied = await client.impact.apply(change, { token: plan.token });
      expect(applied.records).toHaveLength(1);
    });

    it("should plan and import a file whose text, escaped as a JSON string, is larger than a request takes", async () => {
      const kept = await createChannel();
      // Each newline escapes to two characters, so the text of the file escaped as a
      // JSON string is about 7.8 MB, and the file is 3.9 MB.
      const file = new TextEncoder().encode(
        logText([kept.key], "\n".repeat(3_900_000)),
      );
      expect(file.byteLength).toBeLessThan(4 * 1024 * 1024);
      const proj = await client.projects.create({ name: id.create() });
      const change = impact.importFile(file, {
        filename: "Pressures.json",
        parent: project.resourceID(proj.key),
      });
      const plan = await client.impact.plan(change);
      expect(plan.entries.map(({ record }) => record)).toEqual([
        channel.resourceID(kept.key),
      ]);
      const applied = await client.impact.apply(change, { token: plan.token });
      expect(applied.records).toHaveLength(1);
    });

    // sized returns the text of a log of keys padded to size bytes.
    const sized = (size: number, ...keys: channel.Key[]): Uint8Array<ArrayBuffer> =>
      new TextEncoder().encode(logText(keys, " ".repeat(size - logText(keys).length)));

    it("should plan a file of the most bytes that an import takes", async () => {
      const kept = await createChannel();
      const proj = await client.projects.create({ name: id.create() });
      const file = sized(REQUEST_SIZE_LIMIT, kept.key);
      expect(file.byteLength).toEqual(REQUEST_SIZE_LIMIT);
      const plan = await client.impact.plan(
        impact.importFile(file, {
          filename: "Pressures.json",
          parent: project.resourceID(proj.key),
        }),
      );
      expect(plan.entries.map(({ record }) => record)).toEqual([
        channel.resourceID(kept.key),
      ]);
    });

    it("should refuse a file one byte larger than an import takes, before it sends it", async () => {
      const file = sized(REQUEST_SIZE_LIMIT + 1);
      const change = impact.importFile(file, { filename: "Pressures.json" });
      for (const send of [
        async () => await client.impact.plan(change),
        async () => await client.impact.apply(change),
      ]) {
        const err = await send().then(
          () => null,
          (e: unknown) => e,
        );
        expect(err).toBeInstanceOf(TooLargeError);
        expect(err).toHaveProperty(
          "message",
          "the file has 4,194,305 bytes, and an import takes at most 4,194,304",
        );
        // The cause of an HTTP 413 would have no size.
        expect(err).toHaveProperty(
          "cause",
          expect.objectContaining({ size: 4_194_305, limit: 4_194_304 }),
        );
        expect((err as TooLargeError).cause).toBeInstanceOf(RequestTooLarge);
      }
    });

    it("should plan an import with the most picks that an import takes", async () => {
      const kept = await createChannel();
      const picks: impact.Pick[] = Array.from(
        { length: impact.MAX_IMPORT_PICKS },
        (_, i) => ({ record: channel.resourceID(4_294_967_295 - i), effect: "drop" }),
      );
      const plan = await client.impact.plan(
        impact.importFile(logFile(kept.key), { filename: "Pressures.json" }),
        { picks },
      );
      expect(plan.entries.map(({ record }) => record)).toEqual([
        channel.resourceID(kept.key),
      ]);
    });

    it("should refuse an import with more picks than an import takes, before it sends the file", async () => {
      const change = impact.importFile(logFile(), { filename: "Pressures.json" });
      const picks: impact.Pick[] = Array.from(
        { length: impact.MAX_IMPORT_PICKS + 1 },
        (_, i) => ({ record: channel.resourceID(i + 1), effect: "drop" }),
      );
      for (const send of [
        () => client.impact.plan(change, { picks }),
        () => client.impact.apply(change, { picks }),
      ])
        await expect(send()).rejects.toThrow(
          new ValidationError(
            "an import takes at most 2,000 picks, and this one has 2,001",
          ),
        );
    });

    it("should refuse an import with no filename", async () => {
      await expect(
        client.impact.plan(impact.importFile(logFile(), { filename: "" })),
      ).rejects.toSatisfy(ValidationError.matches);
    });
  });
});
