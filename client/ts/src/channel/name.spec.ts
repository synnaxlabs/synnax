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

const STORED = channel.payloadZ.parse({
  key: (1 << 20) | 5,
  handle: "pt_01",
  name: "Inlet pressure",
  leaseholder: 1,
  dataType: DataType.FLOAT32,
  virtual: true,
});

describe("name", () => {
  it("should make the handle from the name, and move it with the name after", async () => {
    const client = createTestClient();
    const suffix = id.create();
    const name = `Outlet ${suffix}`;
    const ch = await client.channels.create({
      name,
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    expect(ch).toMatchObject({ handle: `outlet_${suffix.toLowerCase()}`, name });
    const handle = `inlet_${suffix.toLowerCase()}`;
    await client.channels.rename(ch.key, `Inlet ${suffix}`);
    const renamed = await createTestClient().channels.retrieve(handle);
    expect(renamed).toMatchObject({
      key: ch.key,
      handle,
      name: `Inlet ${suffix}`,
    });
  });

  it("should show the handle of a channel with no name", () => {
    expect(channel.displayName(STORED)).toEqual("Inlet pressure");
    expect(channel.displayName({ ...STORED, name: "" })).toEqual("pt_01");
  });

  it("should apply a set of the name that the Core takes", async () => {
    // A client with no change stream gets no echo, so its cache shows the reduce.
    const client = createTestClient({ cache: false });
    const ch = await client.channels.create({
      handle: id.create(),
      name: "Inlet pressure",
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await client.channels.dispatch(
      ch.key,
      channel.set({ path: ["name"], value: "Outlet pressure" }),
    );
    expect(client.channels.store.get(ch.key)?.name).toEqual("Outlet pressure");
  });

  it.each([
    ["a remove", { type: "remove", remove: { path: [], key: "name" } }],
    ["a set to null", { type: "set", set: { path: ["name"], value: null } }],
  ])("should refuse %s of the name, as the Core does", async (_, action) => {
    const client = createTestClient({ cache: false });
    const ch = await client.channels.create({
      handle: id.create(),
      name: "Inlet pressure",
      dataType: DataType.FLOAT32,
      virtual: true,
    });
    await expect(
      client.channels.dispatch(ch.key, channel.actionZ.parse(action)),
    ).rejects.toThrow(/expected string/);
    expect(client.channels.store.get(ch.key)?.name).toEqual("Inlet pressure");
    expect((await client.channels.retrieve(ch.key)).name).toEqual("Inlet pressure");
  });

  it("should keep the name that a create action carries", () => {
    // The action as the client reads it off the action channel.
    const create = channel.actionZ.parse({
      type: "create",
      create: {
        channel: {
          key: channel.MIN_KEY + 5,
          handle: "pt_01",
          name: "Inlet pressure",
          dataType: "float32",
          virtual: true,
          group: null,
        },
      },
    });
    expect(create.type === "create" && create.create.channel.name).toEqual(
      "Inlet pressure",
    );
  });

  it("should parse a channel whose name the Core took: 1,024 code points", () => {
    const name = "\u{1F600}".repeat(1024);
    expect(channel.payloadZ.safeParse({ ...STORED, name }).success).toBe(true);
    expect(new channel.Channel({ ...STORED, name }).name).toEqual(name);
  });

  it("should keep the name in the payload of a channel", () => {
    expect(new channel.Channel(STORED).payload.name).toEqual("Inlet pressure");
  });
});
