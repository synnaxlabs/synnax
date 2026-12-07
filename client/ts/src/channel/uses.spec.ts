// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished } from "vitest";

import type { channel } from "@/channel";
import { labjack } from "@/labjack";
import { ni } from "@/ni";
import {
  countRequests,
  createTestClient,
  RECONCILE_RETRY,
  waitForStreamLive,
} from "@/testutil";

const client = createTestClient();

const createChannel = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: `used_${id.create()}`,
    dataType: "float32",
    virtual: true,
  });

const createSchematic = async (ch: channel.Channel) => {
  const proj = await client.projects.create({ name: `uses-${id.create()}` });
  return await client.schematics.create({
    project: proj.key,
    name: `uses-${id.create()}`,
    nodes: [
      {
        key: "value",
        position: { x: 0, y: 0 },
        config: { variant: "value", channel: ch.key },
      },
    ],
  });
};

describe("Uses", () => {
  it("should list a schematic that reads the channel", async () => {
    const ch = await createChannel();
    const sch = await createSchematic(ch);
    const [retrieved] = await client.channels.retrieve({
      where: { key: { eq: ch.key } },
      includeUses: true,
    });
    expect(retrieved.uses).toEqual([
      { id: { type: "schematic", key: sch.key }, direction: "read" },
    ]);
  });

  it("should return empty uses for a channel that nothing uses", async () => {
    const ch = await createChannel();
    const [retrieved] = await client.channels.retrieve({
      where: { key: { eq: ch.key } },
      includeUses: true,
    });
    expect(retrieved.uses).toEqual([]);
  });

  it("should list the uses and the path of a channel in one request", async () => {
    const folder = await client.groups.create({ name: id.create(), scope: "channel" });
    const ch = await client.channels.create({
      name: `used_${id.create()}`,
      dataType: "float32",
      virtual: true,
      group: folder.key,
    });
    const sch = await createSchematic(ch);
    // A client that caches no folder reads the path only from the retrieve.
    const later = createTestClient();
    onTestFinished(async () => await later.close());
    const [retrieved] = await later.channels.retrieve({
      where: { key: { eq: ch.key } },
      includeUses: true,
      includePath: true,
    });
    expect(retrieved.uses).toEqual([
      { id: { type: "schematic", key: sch.key }, direction: "read" },
    ]);
    expect(retrieved.path).toEqual(`${folder.name}.${ch.name}`);
  });

  it("should leave uses out when the request does not ask for them", async () => {
    const ch = await createChannel();
    await createSchematic(ch);
    const retrieved = await client.channels.retrieve(ch.key);
    expect(retrieved.uses).toBeUndefined();
  });

  it("should read the uses again after a schematic starts to use the channel", async () => {
    const ch = await createChannel();
    const request = { where: { key: { eq: ch.key } }, includeUses: true };
    await client.channels.retrieve(request);
    const sch = await createSchematic(ch);
    await expect
      .poll(async () => (await client.channels.retrieve(request))[0].uses)
      .toEqual([{ id: { type: "schematic", key: sch.key }, direction: "read" }]);
  });

  it("should read the uses again after an NI device starts to use the channel", async () => {
    await client.connect();
    await waitForStreamLive(client.connection);
    const ch = await createChannel();
    const sch = await createSchematic(ch);
    const live = client.channels.watch({
      where: { key: { eq: ch.key } },
      includeUses: true,
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    const cachedUses = () => live.getCached()?.records[0]?.uses;
    const schematicUse = { id: { type: "schematic", key: sch.key }, direction: "read" };
    expect(cachedUses()).toEqual([schematicUse]);
    const rack = await client.racks.create({ name: `uses-${id.create()}` });
    const dev = await client.ni.devices.create({
      rack: rack.key,
      name: `uses-${id.create()}`,
      resourceName: id.create(),
      model: "PXIe-4300",
    });
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["analog_input", "temperature"], value: ch.key }),
    );
    await expect
      .poll(cachedUses)
      .toEqual([
        { id: { type: "ni_device", key: dev.key }, direction: "write" },
        schematicUse,
      ]);
  });

  it("should read the uses again after a LabJack device starts to use the channel", async () => {
    await client.connect();
    await waitForStreamLive(client.connection);
    const ch = await createChannel();
    const live = client.channels.watch({
      where: { key: { eq: ch.key } },
      includeUses: true,
    });
    onTestFinished(live.onChange(() => {}));
    await live.retrieve();
    const cachedUses = () => live.getCached()?.records[0]?.uses;
    expect(cachedUses()).toEqual([]);
    const rack = await client.racks.create({ name: `uses-${id.create()}` });
    const dev = await client.labjack.devices.create({
      rack: rack.key,
      name: `uses-${id.create()}`,
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
      ports: { model: "t7" },
    });
    await client.labjack.devices.dispatch(
      dev.key,
      labjack.device.set({ path: ["ports", "digital_input"], value: { DIO2: ch.key } }),
    );
    await expect
      .poll(cachedUses)
      .toEqual([{ id: { type: "labjack_device", key: dev.key }, direction: "write" }]);
  });

  it(
    "should fetch a list that reads uses again only for a foreign channel it matches",
    { retry: RECONCILE_RETRY },
    async () => {
      const prefix = `uses_${id.create()}`;
      const otherName = `other_${id.create()}`;
      const c = createTestClient();
      await waitForStreamLive(c.connection);
      const list = c.channels.watch({
        where: { name: { startsWith: prefix } },
        includeUses: true,
      });
      // Lists the foreign channel that the list with uses does not match.
      const others = c.channels.watch({ where: { name: { eq: otherName } } });
      [list, others].forEach((l) => onTestFinished(l.onChange(() => {})));
      await list.retrieve();
      await others.retrieve();
      const count = await countRequests(c);
      const create = async (name: string): Promise<channel.Channel> =>
        await client.channels.create({ name, dataType: "float32", virtual: true });
      const other = await create(otherName);
      await expect
        .poll(() => others.getCached()?.records.map((ch) => ch.key))
        .toEqual([other.key]);
      // Past the debounce of a refetch that the channel could start.
      await sleep.sleep(TimeSpan.milliseconds(250));
      const listFetches = count
        .to("/channel/retrieve")
        .filter((req) => (req as { includeUses?: boolean }).includeUses === true);
      expect(listFetches).toHaveLength(0);
      const matched = await create(`${prefix}_0`);
      await expect
        .poll(() => list.getCached()?.records.map(({ key, uses }) => ({ key, uses })))
        .toEqual([{ key: matched.key, uses: [] }]);
    },
  );
});

describe("Built-in channels", () => {
  it("should match the built-in channels with the built-in line", async () => {
    const cmd = await client.channels.retrieve("sy_task_cmd");
    const user = await createChannel();
    const keys = [cmd.key, user.key];
    const builtin = await client.channels.retrieve({
      where: { key: { in: keys }, builtin: { eq: true } },
    });
    expect(builtin.map((ch) => ch.key)).toEqual([cmd.key]);
    const other = await client.channels.retrieve({
      where: { key: { in: keys }, builtin: { eq: false } },
    });
    expect(other.map((ch) => ch.key)).toEqual([user.key]);
  });
});
