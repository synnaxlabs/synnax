// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { RepeatedUsernameError } from "@synnaxlabs/client";
import { createTestClient, TEST_USER_PASSWORD } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { createUsers } from "./previewUsers.ts";

const newUsers = () =>
  ["Owner", "Engineer", "Operator", "Viewer"].map((role) => ({
    username: id.create(),
    name: `Preview ${role}`,
    role,
  }));

describe("createUsers", () => {
  it("should have the Core hash one password at a time", async () => {
    let running = 0;
    let most = 0;
    const client = createTestClient({
      middleware: [
        async (ctx, next) => {
          if (!ctx.target.endsWith("/auth/password/create")) return await next(ctx);
          running++;
          most = Math.max(most, running);
          try {
            return await next(ctx);
          } finally {
            running--;
          }
        },
      ],
    });
    const users = newUsers();
    await createUsers(client, users, TEST_USER_PASSWORD);
    const usernames = users.map((u) => u.username);
    const passwords = await client.auth.passwords.retrieve({ usernames });
    expect(passwords.map((p) => p.username).sort()).toEqual([...usernames].sort());
    expect(most).toBe(1);
  });

  it("should replace the users of an earlier run", async () => {
    const client = createTestClient();
    const users = newUsers();
    const usernames = users.map((u) => u.username);
    await createUsers(client, users, TEST_USER_PASSWORD);
    const before = await client.auth.passwords.retrieve({ usernames });
    await createUsers(client, users, TEST_USER_PASSWORD);
    const after = await client.auth.passwords.retrieve({ usernames });
    expect(after).toHaveLength(users.length);
    const old = before.map((p) => p.subject.key);
    expect(after.filter((p) => old.includes(p.subject.key))).toEqual([]);
  });

  it("should leave no users when a password cannot be created", async () => {
    const client = createTestClient();
    const name = id.create();
    const [first] = newUsers();
    const users = [
      { ...first, name },
      { ...first, name },
    ];
    await expect(createUsers(client, users, TEST_USER_PASSWORD)).rejects.toThrow(
      RepeatedUsernameError,
    );
    const left = await client.users.retrieve({});
    expect(left.filter((u) => u.name === name)).toEqual([]);
  });

  it("should reject a role that the Core does not have", async () => {
    const [user] = newUsers();
    await expect(
      createUsers(createTestClient(), [{ ...user, role: "Pilot" }], TEST_USER_PASSWORD),
    ).rejects.toThrow("Role Pilot not found");
  });
});
