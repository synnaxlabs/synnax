// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, observe, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { AccessDeniedError, ValidationError } from "@/index";
import {
  countRequests,
  createEmptyRole,
  createTestClient,
  createTestClientAs,
  createTestUser,
  rejectRequests,
  waitForStreamLive,
} from "@/testutil";
import { user } from "@/user";

const client = createTestClient();
const role = await createEmptyRole(client);

const RETRIEVE = "/avatar/retrieve";

// A PNG file of one pixel.
const PICTURE = binary.bytesZ.parse(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
);

const createSubject = async () =>
  user.resourceID((await createTestUser(client, { role: role.key })).user.key);

describe("avatar", () => {
  it("should store the picture of a user as a JPEG", async () => {
    const subject = await createSubject();
    await client.avatars.set(PICTURE, { subject });
    const [a] = await client.avatars.retrieve({ subjects: [subject] });
    if (a.source !== "uploaded") throw new Error("expected a picture");
    expect(a.subject).toEqual(subject);
    expect(Array.from(a.image.slice(0, 3))).toEqual([0xff, 0xd8, 0xff]);
  });

  it("should record that a user wants no picture", async () => {
    const subject = await createSubject();
    await client.avatars.set(PICTURE, { subject });
    await client.avatars.remove({ subject });
    const [a] = await client.avatars.retrieve({ subjects: [subject] });
    expect(a.source).toEqual("removed");
  });

  it("should change and read the caller's own avatar by default", async () => {
    const u = await createTestUser(client, { role: role.key });
    const caller = createTestClientAs(u.username, u.password);
    expect(await caller.avatars.retrieve()).toEqual([]);
    await caller.avatars.set(PICTURE);
    const [a] = await caller.avatars.retrieve();
    expect(a).toMatchObject({
      source: "uploaded",
      subject: user.resourceID(u.user.key),
    });
    await caller.avatars.remove();
    const [removed] = await caller.avatars.retrieve();
    expect(removed.source).toEqual("removed");
  });

  it("should leave out a user with no avatar", async () => {
    const [none, some] = [await createSubject(), await createSubject()];
    await client.avatars.set(PICTURE, { subject: some });
    const avatars = await client.avatars.retrieve({ subjects: [none, some] });
    expect(avatars.map(({ subject }) => subject)).toEqual([some]);
  });

  it("should refuse a file that is not a picture", async () => {
    const subject = await createSubject();
    await expect(
      client.avatars.set(new Uint8Array([1, 2, 3]), { subject }),
    ).rejects.toThrow("must be a JPEG, PNG, GIF, or WebP image");
  });

  it("should deny a caller that may not touch another user's avatar", async () => {
    const subject = await createSubject();
    const u = await createTestUser(client, { role: role.key });
    const caller = createTestClientAs(u.username, u.password);
    await expect(caller.avatars.set(PICTURE, { subject })).rejects.toThrow(
      AccessDeniedError,
    );
    await expect(caller.avatars.remove({ subject })).rejects.toThrow(AccessDeniedError);
    await expect(caller.avatars.retrieve({ subjects: [subject] })).rejects.toThrow(
      AccessDeniedError,
    );
  });

  describe("cache", () => {
    it("should show a change from the same client in its next read", async () => {
      const subject = await createSubject();
      const params = { subjects: [subject] };
      expect(await client.avatars.retrieve(params)).toEqual([]);
      await client.avatars.set(PICTURE, { subject });
      expect(await client.avatars.retrieve(params)).toHaveLength(1);
    });

    it("should not fail a change when the read after it fails", async () => {
      const subject = await createSubject();
      const params = { subjects: [subject] };
      const reader = createTestClient({ onInternalError: () => {} });
      expect(await reader.avatars.retrieve(params)).toEqual([]);
      rejectRequests(
        reader,
        (target) => target === RETRIEVE,
        new ValidationError("no"),
      );
      await reader.avatars.set(PICTURE, { subject });
      expect(await client.avatars.retrieve(params)).toHaveLength(1);
    });

    it("should ask the Core once for a user with no avatar", async () => {
      const reader = createTestClient();
      const params = { subjects: [await createSubject()] };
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
      const subjects = await Promise.all(Array.from({ length: 5 }, createSubject));
      const requests = await countRequests(reader);
      await Promise.all(
        subjects.map(async (s) => await reader.avatars.retrieve({ subjects: [s] })),
      );
      expect(requests.to(RETRIEVE)).toHaveLength(1);
    });

    it("should follow a change that another client makes", async () => {
      const watcher = createTestClient();
      const subject = await createSubject();
      const live = watcher.avatars.watch({ subjects: [subject] });
      const stop = live.onChange(() => {});
      expect(await live.retrieve()).toEqual([]);
      await waitForStreamLive(watcher.connection);
      const until = async (source: string | undefined) =>
        await observe.until(
          live,
          () => live.getCached(),
          (v) => Array.isArray(v) && v[0]?.source === source,
        );
      await client.avatars.set(PICTURE, { subject });
      await until("uploaded");
      await client.avatars.remove({ subject });
      await until("removed");
      await client.users.delete(subject.key);
      await until(undefined);
      stop();
    });

    it("should download no picture that it did not read", async () => {
      const watcher = createTestClient();
      const [read, other] = [await createSubject(), await createSubject()];
      const live = watcher.avatars.watch({ subjects: [read] });
      const stop = live.onChange(() => {});
      await live.retrieve();
      const requests = await countRequests(watcher);
      await client.avatars.set(PICTURE, { subject: other });
      await client.avatars.set(PICTURE, { subject: read });
      await expect
        .poll(() => requests.to(RETRIEVE))
        .toEqual([expect.objectContaining({ subjects: [read] })]);
      stop();
    });
  });

  it("should refuse a user that does not exist", async () => {
    const subject = user.resourceID(uuid.create());
    await expect(client.avatars.set(PICTURE, { subject })).rejects.toThrow(
      `user ${subject.key} does not exist`,
    );
  });
});
