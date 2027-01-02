// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { createTestClient, waitForCacheCurrent } from "@/testutil";

// A client with no change stream gets no echo, so its cache shows the reduce.
const client = createTestClient({ cache: false });

const create = async (unit?: string) =>
  await client.channels.create({
    name: id.create(),
    dataType: DataType.FLOAT32,
    virtual: true,
    unit,
  });

// The key of bar as a later unit of a channel.
const LATER_BAR = 55294;

const cachedUnit = ({ channels }: typeof client, key: channel.Key) => {
  const ch = channels.store.get(key);
  return [ch?.unit, ch?.unitKey, ch?.units];
};

describe("unit", () => {
  it("should create a channel with the symbol of its unit", async () => {
    const ch = await create(" PSI");
    expect(ch.unit).toEqual("psi");
    expect(ch.units).toEqual({ [channel.UNLABELED_UNIT]: "psi" });
    expect((await client.channels.retrieve(ch.key)).unit).toEqual("psi");
  });

  it("should create a channel with no unit", async () => {
    const ch = await create();
    expect(ch.unit).toEqual("");
    expect(ch.units).toBeUndefined();
  });

  it("should keep the unit through a change to text and back", async () => {
    const ch = await create("psi");
    const setType = (value: string): channel.Action =>
      channel.set({ path: ["data_type"], value });
    await client.channels.dispatch(ch.key, [setType("string"), setType("float64")]);
    const { unit, units } = await client.channels.retrieve(ch.key);
    expect({ unit, units }).toEqual({ unit: "psi", units: { 0: "psi" } });
  });

  it.each<[string, channel.Action[]]>([
    ["another unit", [channel.setUnit({ unit: " BAR" })]],
    [
      "a label of the entry that the Core picks",
      [
        channel.setUnit({ unit: "bar" }),
        channel.labelUnit({ key: LATER_BAR, unit: "kPa" }),
      ],
    ],
    [
      "an emptied label",
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "" })],
    ],
    [
      "another way to write a label",
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "BAR " })],
    ],
  ])("should hold %s as the Core stores it", async (_, actions) => {
    const ch = await create("psi");
    await client.channels.dispatch(ch.key, actions);
    const stored = await createTestClient({ cache: false }).channels.retrieve(ch.key);
    expect(cachedUnit(client, ch.key)).toEqual([
      stored.unit,
      stored.unitKey,
      stored.units,
    ]);
  });

  it("should show a new unit beside the old entry until the Core answers", async () => {
    const ch = await create("psi");
    const sent = client.channels.dispatch(ch.key, [
      channel.setUnit({ unit: "bar" }),
      channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "kPa" }),
    ]);
    expect(cachedUnit(client, ch.key)).toEqual(["bar", 0, { 0: "kPa" }]);
    await sent;
    expect(cachedUnit(client, ch.key)).toEqual([
      "bar",
      LATER_BAR,
      { 0: "kPa", [LATER_BAR]: "bar" },
    ]);
  });

  it("should take back a unit that the Core refuses", async () => {
    // The Core refuses a change while a writer has a stored channel open.
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      unit: "psi",
    });
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: ch.key,
    });
    try {
      const sent = client.channels.dispatch(ch.key, channel.setUnit({ unit: "bar" }));
      expect(cachedUnit(client, ch.key)).toEqual(["bar", 0, { 0: "psi" }]);
      await expect(sent).rejects.toThrow("cannot change the unit while");
      expect(cachedUnit(client, ch.key)).toEqual(["psi", 0, { 0: "psi" }]);
    } finally {
      await writer.close();
    }
  });

  it("should learn a unit that another client sets", async () => {
    const live = createTestClient();
    await waitForCacheCurrent(live);
    const ch = await create("psi");
    await live.channels.retrieve(ch.key);
    await client.channels.dispatch(ch.key, channel.setUnit({ unit: "bar" }));
    await expect
      .poll(() => cachedUnit(live, ch.key))
      .toEqual(["bar", LATER_BAR, { 0: "psi", [LATER_BAR]: "bar" }]);
  });

  it("should learn a unit that a writer adds", async () => {
    const live = createTestClient();
    await waitForCacheCurrent(live);
    const ch = await create("psi");
    await live.channels.retrieve(ch.key);
    const writer = await client.openWriter({
      start: TimeStamp.now(),
      channels: ch.key,
      unit: "bar",
    });
    try {
      await expect
        .poll(() => live.channels.store.get(ch.key)?.units)
        .toEqual({ [channel.UNLABELED_UNIT]: "psi", [LATER_BAR]: "bar" });
      expect(live.channels.store.get(ch.key)?.unit).toEqual("psi");
    } finally {
      await writer.close();
    }
  });

  it("should learn the units of a channel that replaces another one", async () => {
    const live = createTestClient();
    await waitForCacheCurrent(live);
    const old = await create("psi");
    // The calculation keeps psi, so the new channel gets it as an earlier unit.
    await client.calculations.create({
      name: id.create(),
      expression: `return ${old.name} * 2`,
    });
    await client.channels.delete(old.key);
    const { key } = await client.channels.create({
      name: old.name,
      dataType: DataType.FLOAT32,
      virtual: true,
      unit: "bar",
    });
    // A new client has no copy of the channel, so it reads what the Core stores.
    const fresh = createTestClient({ cache: false });
    const { unit, units } = await fresh.channels.retrieve(key);
    expect(unit).toEqual("bar");
    expect(Object.values(units ?? {}).sort()).toEqual(["bar", "psi"]);
    await expect.poll(() => live.channels.store.get(key)?.units).toEqual(units);
    expect(live.channels.store.get(key)?.unit).toEqual("bar");
  });

  it("should read the unit that a create action carries", () => {
    const action = channel.actionZ.parse({
      type: "create",
      create: {
        channel: {
          key: channel.MIN_KEY + 5,
          name: "pt_01",
          dataType: "float32",
          virtual: true,
          description: "",
          unit: 2,
          units: { 1: "psi", 2: "bar" },
        },
      },
    });
    expect(action.type === "create" && action.create.channel.units).toEqual({
      1: "psi",
      2: "bar",
    });
  });
});
