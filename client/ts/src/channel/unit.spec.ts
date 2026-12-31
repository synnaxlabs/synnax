// Copyright 2026 Synnax Labs, Inc.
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

  it("should refuse to change the unit of a channel or to take it off", async () => {
    const ch = await create("psi");
    for (const unit of ["bar", ""])
      await expect(
        client.channels.dispatch(ch.key, channel.setUnit({ unit })),
      ).rejects.toThrow('already has the unit "psi"');
  });

  it("should keep the unit through a change to text and back", async () => {
    const ch = await create("psi");
    const setType = (value: string): channel.Action =>
      channel.set({ path: ["data_type"], value });
    await client.channels.dispatch(ch.key, [setType("string"), setType("float64")]);
    const { unit, units } = await client.channels.retrieve(ch.key);
    expect({ unit, units }).toEqual({ unit: "psi", units: { 0: "psi" } });
  });

  it.each<[string, string | undefined, channel.Action[]]>([
    ["a first unit", undefined, [channel.setUnit({ unit: "psi" })]],
    [
      "an emptied label",
      "psi",
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "" })],
    ],
    [
      "a unit after an emptied label",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: 1, unit: "" }),
        channel.setUnit({ unit: "bar" }),
      ],
    ],
    [
      "a wrong label of the unit it was created in",
      "psi",
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" })],
    ],
    [
      "a wrong label of a later unit",
      undefined,
      [channel.setUnit({ unit: "psi" }), channel.labelUnit({ key: 1, unit: "bar" })],
    ],
    [
      "a label of the samples from before units",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "V" }),
      ],
    ],
    [
      "a label of a channel with no unit",
      undefined,
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" })],
    ],
    [
      "the unit of labeled old samples",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "V" }),
        channel.labelUnit({ key: 1, unit: "" }),
        channel.setUnit({ unit: "V" }),
      ],
    ],
    [
      "two entries with one text",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" }),
        channel.labelUnit({ key: 1, unit: "bar" }),
      ],
    ],
    [
      "a new text of the current entry when a later one has its text",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "V" }),
        channel.labelUnit({ key: 1, unit: "" }),
        channel.setUnit({ unit: "V" }),
        channel.labelUnit({ key: 1, unit: "V" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" }),
      ],
    ],
  ])("should reduce %s as the Core does", async (_, unit, actions) => {
    const ch = await create(unit);
    await client.channels.dispatch(ch.key, actions);
    const cached = client.channels.store.get(ch.key);
    const stored = await createTestClient({ cache: false }).channels.retrieve(ch.key);
    expect([cached?.unit, cached?.unitKey, cached?.units]).toEqual([
      stored.unit,
      stored.unitKey,
      stored.units,
    ]);
  });

  it("should reduce the units of an origin as the Core does", async () => {
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
      origin: { core: crypto.randomUUID(), channel: 7 },
    });
    await client.channels.dispatch(ch.key, [
      channel.mirrorUnits({ unit: 2, units: { 1: "V", 2: "bar" } }),
      channel.mirrorUnits({ unit: 1, units: { 1: "psi" } }),
    ]);
    const expected = { unit: "psi", unitKey: 1, units: { 1: "psi", 2: "bar" } };
    expect(client.channels.store.get(ch.key)).toMatchObject(expected);
    const reader = createTestClient({ cache: false });
    expect(await reader.channels.retrieve(ch.key)).toMatchObject(expected);
  });

  it("should refuse the units of an origin for a channel that is no copy", async () => {
    const ch = await create();
    await expect(
      client.channels.dispatch(
        ch.key,
        channel.mirrorUnits({ unit: 0, units: { 0: "psi" } }),
      ),
    ).rejects.toThrow("is no copy");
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
        .toEqual({ [channel.UNLABELED_UNIT]: "psi", 1: "bar" });
      expect(live.channels.store.get(ch.key)?.unit).toEqual("psi");
    } finally {
      await writer.close();
    }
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
