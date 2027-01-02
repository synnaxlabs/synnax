// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, uuid } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { git } from "@/git";
import { NotFoundError, PathError } from "@/index";
import { query } from "@/query";
import { createTestClient, waitForStreamLive } from "@/testutil";

// Nothing listens on this port, so each fetch ends at once with an error.
const URL = "https://127.0.0.1:9/fridge/rig.git";

const client = createTestClient();

const clear = async (): Promise<void> => {
  const remotes = await createTestClient().git.remotes.retrieve({});
  await client.git.remotes.delete(remotes.map(({ key }) => key));
};

const create = async (): Promise<git.remote.Remote> => {
  const { key } = await client.secrets.create({
    name: `Git token ${id.create()}`,
    source: "stored",
    value: "abc",
  });
  return await client.git.remotes.create({
    url: URL,
    auth: { type: "token", username: "rig", token: key },
  });
};

describe("git.remote.Client", () => {
  // A Core holds one remote.
  beforeEach(clear);
  afterEach(clear);

  describe("create", () => {
    it("should follow the main branch and trust the system roots by default", async () => {
      const remote = await create();
      expect(remote).toMatchObject({
        url: URL,
        branch: "main",
        folder: "",
        auth: {
          type: "token",
          username: "rig",
          serverTrust: { type: "system_roots" },
        },
      });
      expect(await createTestClient().git.remotes.retrieve(remote.key)).toEqual(remote);
    });

    it("should refuse a second remote", async () => {
      await create();
      await expect(create()).rejects.toThrow("has a Git remote already");
    });

    it("should refuse a password in the address, before any send", () => {
      const { success } = git.remote.remoteZ.safeParse({
        url: "https://rig:abc@github.com/fridge/rig.git",
        auth: { type: "token", username: "rig", token: uuid.create() },
      });
      expect(success).toBe(false);
    });
  });

  describe("retrieve", () => {
    it("should retrieve the only remote of the Core", async () => {
      const remote = await create();
      const fresh = createTestClient();
      expect(await fresh.git.remotes.retrieve({ one: true })).toEqual(remote);
      expect(await fresh.git.remotes.retrieve({})).toEqual([remote]);
    });

    it("should not find a remote that is not there", async () => {
      await expect(client.git.remotes.retrieve(uuid.create())).rejects.toThrow(
        NotFoundError,
      );
    });
  });

  describe("dispatch", () => {
    it("should change a field in the Core and in other clients", async () => {
      const remote = await create();
      const other = createTestClient();
      await other.connect();
      await other.git.remotes.retrieve(remote.key);
      await waitForStreamLive(other.connection);
      await client.git.remotes.dispatch(
        remote.key,
        git.remote.set({ path: ["folder"], value: "synnax" }),
      );
      await expect
        .poll(() => {
          const cached = other.git.remotes.watch(remote.key).getCached();
          return query.isLive(cached) ? cached.folder : undefined;
        })
        .toBe("synnax");
    });

    it("should refuse a branch that Git refuses", async () => {
      const { key } = await create();
      await expect(
        client.git.remotes.dispatch(
          key,
          git.remote.set({ path: ["branch"], value: "stand..3" }),
        ),
      ).rejects.toThrow(PathError);
      expect((await client.git.remotes.retrieve(key)).branch).toBe("main");
    });

    it("should refuse to set the key", async () => {
      const { key } = await create();
      await expect(
        client.git.remotes.dispatch(
          key,
          git.remote.set({ path: ["key"], value: uuid.create() }),
        ),
      ).rejects.toThrow('no editable field at "key"');
    });
  });

  describe("status", () => {
    it("should tell that a fetch failed", async () => {
      const { key } = await create();
      const owner = git.remote.resourceID(key);
      await expect
        .poll(async () => await createTestClient().statuses.retrieveOwned([owner]))
        .toMatchObject([
          { variant: "error", name: URL, message: "Failed to fetch main" },
        ]);
    });
  });

  describe("changes and commit", () => {
    it("should fail when the Core has no remote", async () => {
      await expect(client.git.changes.retrieve()).rejects.toThrow(NotFoundError);
      await expect(client.git.commit("Change the rig")).rejects.toThrow(NotFoundError);
    });
  });

  describe("push", () => {
    it("should fail when the host does not answer", async () => {
      await create();
      await expect(client.git.push()).rejects.toThrow("127.0.0.1:9");
    });

    it("should fail when the Core has no remote", async () => {
      await expect(client.git.push()).rejects.toThrow(NotFoundError);
    });
  });

  describe("delete", () => {
    it("should delete the remote", async () => {
      const { key } = await create();
      await client.git.remotes.delete(key);
      expect(await createTestClient().git.remotes.retrieve({})).toEqual([]);
    });
  });
});
