// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { control, DataType, id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { createTestClient } from "@/testutil";

const STORED = channel.payloadZ.parse({
  key: (1 << 20) | 5,
  name: "pt_01",
  leaseholder: 1,
  dataType: DataType.FLOAT32,
  virtual: true,
  description: "Inlet pressure",
});

describe("description", () => {
  it("should apply a set of the description that the Core takes", async () => {
    // A client with no change stream gets no echo, so its cache shows the reduce.
    const client = createTestClient({ cache: false });
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
      description: "Inlet pressure",
    });
    await client.channels.dispatch(
      ch.key,
      channel.set({ path: ["description"], value: "Outlet pressure" }),
    );
    expect(client.channels.store.get(ch.key)?.description).toEqual("Outlet pressure");
  });

  it.each([
    ["a remove", { type: "remove", remove: { path: [], key: "description" } }],
    ["a set to null", { type: "set", set: { path: ["description"], value: null } }],
  ])("should refuse %s of the description, as the Core does", async (_, action) => {
    const client = createTestClient({ cache: false });
    const ch = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      virtual: true,
      description: "Inlet pressure",
    });
    await expect(
      client.channels.dispatch(ch.key, channel.actionZ.parse(action)),
    ).rejects.toThrow(/expected string/);
    expect(client.channels.store.get(ch.key)?.description).toEqual("Inlet pressure");
    expect((await client.channels.retrieve(ch.key)).description).toEqual(
      "Inlet pressure",
    );
  });

  it("should keep the description that a create action carries", () => {
    // The action as the client reads it off the action channel.
    const create = channel.actionZ.parse({
      type: "create",
      create: {
        channel: {
          name: "pt_01",
          leaseholder: 1,
          dataType: "float32",
          isIndex: false,
          localKey: 5,
          localIndex: 0,
          virtual: true,
          concurrency: control.Concurrency.exclusive,
          operations: [],
          expression: "",
          group: null,
          description: "Inlet pressure",
        },
      },
    });
    expect(create.type === "create" && create.create.channel.description).toEqual(
      "Inlet pressure",
    );
  });

  it("should parse a channel whose description the Core took: 1,024 code points", () => {
    const description = "\u{1F600}".repeat(1024);
    expect(channel.payloadZ.safeParse({ ...STORED, description }).success).toBe(true);
    expect(new channel.Channel({ ...STORED, description }).description).toEqual(
      description,
    );
  });

  it("should keep the description in the payload of a channel", () => {
    expect(new channel.Channel(STORED).payload.description).toEqual("Inlet pressure");
  });
});
