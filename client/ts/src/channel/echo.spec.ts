// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, deep, id } from "@synnaxlabs/x";
import { beforeAll, describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { createTestClient, waitForStreamLive } from "@/testutil";

const client = createTestClient();
// The watcher creates nothing, so its cache holds only what the change stream sends.
const watcher = createTestClient();

describe("create echo", () => {
  beforeAll(async () => {
    await watcher.connect();
    await waitForStreamLive(watcher.connection);
  });

  const createParent = async () => ({
    project: (await client.projects.create({ name: id.create() })).key,
  });
  const createFolder = async () => ({
    group: (await client.groups.create({ name: id.create(), scope: "channel" })).key,
  });

  it.each<[string, () => Promise<Partial<channel.New>>]>([
    ["a data channel", async () => ({})],
    ["a virtual channel", async () => ({ virtual: true })],
    ["a described channel", async () => ({ description: "Inlet pressure" })],
    ["a channel in a project", createParent],
    ["a channel in a group", createFolder],
    ["a channel with a unit", async () => ({ unit: "psi" })],
  ])("should equal the create reply in every field for %s", async (_, fields) => {
    const { payload } = await client.channels.create({
      name: id.create(),
      dataType: DataType.FLOAT32,
      ...(await fields()),
    });
    await expect.poll(() => watcher.channels.store.has(payload.key)).toBe(true);
    const echo = watcher.channels.store.get(payload.key)?.payload;
    expect(echo).toEqual(payload);
    // The cache keeps its channel only when the two are equal in this stricter way.
    expect(deep.equal(echo, payload)).toBe(true);
  });
});
