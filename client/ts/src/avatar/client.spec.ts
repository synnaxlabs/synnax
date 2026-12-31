// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe, uuid } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { AccessDeniedError, ValidationError } from "@/index";
import {
  countRequests,
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestUser,
  rejectRequests,
  TEST_PICTURE,
  waitForStreamLive,
} from "@/testutil";
import { user } from "@/user";

const client = createTestClient();
const role = await createEmptyRole(client);

const RETRIEVE = "/avatar/retrieve";

const createUser = async (): Promise<user.Key> =>
  (await createTestUser(client, { role: role.key })).user.key;

describe("avatar", () => {
  it("should store the picture of a user as a JPEG", async () => {
    const key = await createUser();
    await client.avatars.set(TEST_PICTURE, { user: key });
    const a = mustAt(await client.avatars.retrieve({ users: [key] }), 0);
    if (a.source !== "uploaded") throw new Error("expected a picture");
    expect(a.subject).toEqual(user.resourceID(key));
    expect(Array.from(a.image.slice(0, 3))).toEqual([0xff, 0xd8, 0xff]);
  });

  it("should record that a user wants no picture", async () => {
    const key = await createUser();
    await client.avatars.set(TEST_PICTURE, { user: key });
    await client.avatars.remove({ user: key });
    const a = mustAt(await client.avatars.retrieve({ users: [key] }), 0);
    expect(a.source).toEqual("removed");
  });

  it("should delete the avatar of a user", async () => {
    const key = await createUser();
    const params = { users: [key] };
    await client.avatars.remove({ user: key });
    expect(await client.avatars.retrieve(params)).toHaveLength(1);
    await client.avatars.reset({ user: key });
    expect(await client.avatars.retrieve(params)).toEqual([]);
  });

  it("should change and read the caller's own avatar by default", async () => {
    const u = await createTestUser(client, { role: role.key });
    const caller = createTestClientAs(u.username, u.password);
    expect(await caller.avatars.retrieve()).toEqual([]);
    await caller.avatars.set(TEST_PICTURE);
    const a = mustAt(await caller.avatars.retrieve(), 0);
    expect(a).toMatchObject({
      source: "uploaded",
      subject: user.resourceID(u.user.key),
    });
    await caller.avatars.remove();
    const removed = mustAt(await caller.avatars.retrieve(), 0);
    expect(removed.source).toEqual("removed");
    await caller.avatars.reset();
    expect(await caller.avatars.retrieve()).toEqual([]);
  });

  it("should leave out a user with no avatar", async () => {
    const [none, some] = [await createUser(), await createUser()];
    await client.avatars.set(TEST_PICTURE, { user: some });
    const avatars = await client.avatars.retrieve({ users: [none, some] });
    expect(avatars.map(({ subject }) => subject.key)).toEqual([some]);
  });

  it("should refuse a file that is not a picture", async () => {
    const key = await createUser();
    await expect(
      client.avatars.set(new Uint8Array([1, 2, 3]), { user: key }),
    ).rejects.toThrow("must be a JPEG, PNG, GIF, or WebP image");
  });

  it("should deny a caller that may not touch another user's avatar", async () => {
    const key = await createUser();
    const u = await createTestUser(client, { role: role.key });
    const caller = createTestClientAs(u.username, u.password);
    await expect(caller.avatars.set(TEST_PICTURE, { user: key })).rejects.toThrow(
      AccessDeniedError,
    );
    await expect(caller.avatars.remove({ user: key })).rejects.toThrow(
      AccessDeniedError,
    );
    await client.avatars.remove({ user: key });
    await expect(caller.avatars.reset({ user: key })).rejects.toThrow(
      AccessDeniedError,
    );
    await expect(caller.avatars.retrieve({ users: [key] })).rejects.toThrow(
      AccessDeniedError,
    );
  });

  describe("cache", () => {
    it("should show a change from the same client in its next read", async () => {
      const key = await createUser();
      const params = { users: [key] };
      expect(await client.avatars.retrieve(params)).toEqual([]);
      await client.avatars.set(TEST_PICTURE, { user: key });
      expect(await client.avatars.retrieve(params)).toHaveLength(1);
    });

    it("should not fail a change when the read after it fails", async () => {
      const key = await createUser();
      const params = { users: [key] };
      const reader = createTestClient({ onInternalError: () => {} });
      expect(await reader.avatars.retrieve(params)).toEqual([]);
      rejectRequests(
        reader,
        (target) => target === RETRIEVE,
        new ValidationError("no"),
      );
      await reader.avatars.set(TEST_PICTURE, { user: key });
      expect(await client.avatars.retrieve(params)).toHaveLength(1);
    });

    it("should ask the Core once for a user with no avatar", async () => {
      const reader = createTestClient();
      const params = { users: [await createUser()] };
      await waitForStreamLive(reader.connection);
      const stop = reader.avatars.watch(params).onChange(() => {});
      expect(await reader.avatars.retrieve(params)).toEqual([]);
      const requests = await countRequests(reader);
      expect(await reader.avatars.retrieve(params)).toEqual([]);
      expect(requests.to(RETRIEVE)).toHaveLength(0);
      stop();
    });

    it("should read the avatars of many users in one request", async () => {
      const reader = createTestClient();
      const users = await Promise.all(Array.from({ length: 5 }, createUser));
      const requests = await countRequests(reader);
      await Promise.all(
        users.map(async (u) => await reader.avatars.retrieve({ users: [u] })),
      );
      expect(requests.to(RETRIEVE)).toHaveLength(1);
    });

    it("should follow a change that another client makes", async () => {
      const watcher = createTestClient();
      const key = await createUser();
      const live = watcher.avatars.watch({ users: [key] });
      const stop = live.onChange(() => {});
      expect(await live.retrieve()).toEqual([]);
      await waitForStreamLive(watcher.connection);
      const until = async (source: string | undefined) =>
        await observe.until(
          live,
          () => live.getCached(),
          (v) => Array.isArray(v) && v[0]?.source === source,
        );
      await client.avatars.set(TEST_PICTURE, { user: key });
      await until("uploaded");
      await client.avatars.remove({ user: key });
      await until("removed");
      await client.users.delete(key);
      await until(undefined);
      stop();
    });

    it("should download no picture that it did not read", async () => {
      const watcher = createTestClient();
      const [read, other] = [await createUser(), await createUser()];
      const live = watcher.avatars.watch({ users: [read] });
      const stop = live.onChange(() => {});
      await live.retrieve();
      const requests = await countRequests(watcher);
      await client.avatars.set(TEST_PICTURE, { user: other });
      await client.avatars.set(TEST_PICTURE, { user: read });
      await expect
        .poll(() => requests.to(RETRIEVE))
        .toEqual([expect.objectContaining({ subjects: [user.resourceID(read)] })]);
      stop();
    });
  });

  it("should refuse a user that does not exist", async () => {
    const key = uuid.create();
    await expect(client.avatars.set(TEST_PICTURE, { user: key })).rejects.toThrow(
      `user ${key} does not exist`,
    );
  });
});
