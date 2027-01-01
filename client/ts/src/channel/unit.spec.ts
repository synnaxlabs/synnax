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

// The keys of psi as the first unit of a channel, and of bar as a later one.
const PSI = 7483;
const LATER_BAR = 55294;
// A later unit that takes the last key.
const LAST = "unit 4798";

// Leaves a channel with no unit whose old samples are in V, so its next unit is not its
// first.
const labeledOld = [
  channel.setUnit({ unit: "psi" }),
  channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "V" }),
  channel.labelUnit({ key: PSI, unit: "" }),
];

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

  it.each<[string, string | undefined, channel.Action[]]>([
    ["a first unit", undefined, [channel.setUnit({ unit: "psi" })]],
    ["another unit", "psi", [channel.setUnit({ unit: "bar" })]],
    [
      "a unit that the channel had before",
      "psi",
      [channel.setUnit({ unit: "bar" }), channel.setUnit({ unit: "psi" })],
    ],
    [
      "two stretches with no unit",
      "psi",
      [
        channel.setUnit({ unit: "" }),
        channel.setUnit({ unit: "bar" }),
        channel.setUnit({ unit: "" }),
      ],
    ],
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
        channel.labelUnit({ key: PSI, unit: "" }),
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
      [channel.setUnit({ unit: "psi" }), channel.labelUnit({ key: PSI, unit: "bar" })],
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
        channel.labelUnit({ key: PSI, unit: "" }),
        channel.setUnit({ unit: "V" }),
      ],
    ],
    [
      "two entries with one text",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" }),
        channel.labelUnit({ key: PSI, unit: "bar" }),
      ],
    ],
    [
      "a new text of the current entry when a later one has its text",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "V" }),
        channel.labelUnit({ key: PSI, unit: "" }),
        channel.setUnit({ unit: "V" }),
        channel.labelUnit({ key: PSI, unit: "V" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "bar" }),
      ],
    ],
    ["another way to write a unit", undefined, [channel.setUnit({ unit: " PSI" })]],
    [
      "another way to write a label",
      "psi",
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "BAR " })],
    ],
    [
      "a unit with characters of several bytes",
      undefined,
      [channel.setUnit({ unit: "°C" })],
    ],
    ["text that no list holds", undefined, [channel.setUnit({ unit: "widgets" })]],
    [
      "a unit after a first one that lost its text",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.labelUnit({ key: PSI, unit: "" }),
        channel.setUnit({ unit: "psi" }),
      ],
    ],
    [
      "a unit above the lowest one with text",
      undefined,
      [
        ...labeledOld,
        channel.setUnit({ unit: "bar" }),
        channel.labelUnit({ key: LATER_BAR, unit: "" }),
        channel.setUnit({ unit: "V" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "" }),
        channel.labelUnit({ key: LATER_BAR, unit: "bar" }),
        channel.setUnit({ unit: "kPa" }),
      ],
    ],
    [
      "a later unit whose key an emptied label has",
      undefined,
      [
        ...labeledOld,
        channel.setUnit({ unit: "bar" }),
        channel.labelUnit({ key: LATER_BAR, unit: "" }),
        channel.setUnit({ unit: "bar" }),
      ],
    ],
    [
      "a later unit after the last key",
      undefined,
      [
        ...labeledOld,
        channel.setUnit({ unit: LAST }),
        channel.labelUnit({ key: 65533, unit: "" }),
        channel.setUnit({ unit: LAST }),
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

  it("should refuse a unit when no entry is left", async () => {
    const ch = await create();
    await client.channels.dispatch(ch.key, [
      ...labeledOld,
      channel.setUnit({ unit: LAST }),
      channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "" }),
    ]);
    const units = { [channel.UNLABELED_UNIT]: "", [PSI]: "", 65533: LAST };
    expect(client.channels.store.get(ch.key)?.units).toEqual(units);
    await expect(
      client.channels.dispatch(ch.key, channel.setUnit({ unit: "bar" })),
    ).rejects.toThrow("has had too many units");
    expect(client.channels.store.get(ch.key)?.units).toEqual(units);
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
