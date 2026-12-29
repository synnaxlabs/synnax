// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { createTestClient } from "@/testutil";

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

  it("should refuse a unit on a channel of text", async () => {
    await expect(
      client.channels.create({
        name: id.create(),
        dataType: DataType.STRING,
        virtual: true,
        unit: "psi",
      }),
    ).rejects.toThrow("holds no numbers, so it cannot have a unit");
  });

  it.each<[string, string | undefined, channel.Action[]]>([
    ["a first unit", undefined, [channel.setUnit({ unit: "psi" })]],
    ["a unit taken off", "psi", [channel.setUnit({ unit: "" })]],
    [
      "a unit taken off a channel with samples from before units",
      undefined,
      [
        channel.setUnit({ unit: "psi" }),
        channel.setUnit({ unit: "" }),
        channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" }),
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
      "a label of the samples with a lost unit",
      "psi",
      [channel.labelUnit({ key: channel.LOST_UNIT, unit: "psi" })],
    ],
    [
      "a label of a channel with no unit",
      undefined,
      [channel.labelUnit({ key: channel.UNLABELED_UNIT, unit: "psi" })],
    ],
    [
      "a unit that comes back",
      "psi",
      [channel.setUnit({ unit: "" }), channel.setUnit({ unit: "psi" })],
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
  ])("should reduce %s as the Core does", async (_, unit, actions) => {
    const ch = await create(unit);
    await client.channels.dispatch(ch.key, actions);
    const cached = client.channels.store.get(ch.key);
    const stored = await createTestClient({ cache: false }).channels.retrieve(ch.key);
    expect([cached?.unit, cached?.units]).toEqual([stored.unit, stored.units]);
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
