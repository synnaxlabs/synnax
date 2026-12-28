// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { beforeAll, describe, expect, it, onTestFinished } from "vitest";

import { NotFoundError } from "@/index";
import { link } from "@/link";
import { query } from "@/query";
import { createTestClient, expectLive, waitForStreamLive } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

describe("Link", () => {
  let secret: string;
  beforeAll(async () => {
    // A Core with no name holds no link.
    await client.core.rename("Core B");
    ({ key: secret } = await client.secrets.create({
      name: uniqueName("Core A API key"),
      source: "stored",
      value: "key",
    }));
  });

  const create = async (name = uniqueName("Core A")): Promise<link.Link> =>
    await client.links.create({
      name,
      route: { type: "dial", address: { host: "core-a.example.com" } },
      secret,
    });

  describe("create", () => {
    it("should store a link with its defaults, not connected", async () => {
      const created = await create();
      expect(created.route).toEqual({
        type: "dial",
        address: { host: "core-a.example.com" },
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
        twoWay: false,
      });
      const { status, ...stored } = await client.links.retrieve({
        key: created.key,
        includeStatus: true,
      });
      expect(stored).toEqual(created);
      expect(status?.message).toEqual("Not connected");
      expect(status?.details).toEqual({ link: created.key, connected: false });
    });

    it("should refuse a secret that does not exist", async () => {
      await expect(
        client.links.create({
          name: uniqueName("Core A"),
          route: { type: "dial", address: { host: "core-a.example.com" } },
          secret: uuid.create(),
        }),
      ).rejects.toThrow("does not exist");
    });
  });

  it("should apply actions to the stored and the cached link", async () => {
    const { key } = await create();
    const name = uniqueName("Core C");
    await client.links.dispatch(key, link.set({ path: ["name"], value: name }));
    expect(expectLive(client.links.watch(key).getCached()).name).toEqual(name);
    // A new client has nothing in its cache, so it shows what the Core stored.
    expect((await createTestClient().links.retrieve({ key })).name).toEqual(name);
  });

  it("should delete a link", async () => {
    const { key } = await create();
    await client.links.delete(key);
    await expect(client.links.retrieve({ key })).rejects.toThrow(NotFoundError);
  });

  it("should show a change that another client makes", async () => {
    const { key } = await create();
    onTestFinished(client.links.watch(key).onChange(() => {}));
    await waitForStreamLive(client.connection);
    const name = uniqueName("Core C");
    await other.links.dispatch(key, link.set({ path: ["name"], value: name }));
    await expect
      .poll(() => {
        const cached = client.links.watch(key).getCached();
        return query.isLive(cached) ? cached.name : undefined;
      })
      .toEqual(name);
  });
});
