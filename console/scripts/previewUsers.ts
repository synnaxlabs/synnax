// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Synnax, user } from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

export interface PreviewUser {
  username: string;
  name: string;
  /** The name of a role that the Core holds. */
  role: string;
}

/**
 * Creates users that log in with password. A user that already has one of the usernames
 * is replaced. When a password cannot be created, none of the users stay.
 *
 * @throws Error when the Core has no role with one of the names.
 */
export const createUsers = async (
  client: Synnax,
  users: PreviewUser[],
  password: string,
): Promise<void> => {
  const roles = await client.access.roles.retrieve({});
  const roleKey = (name: string): string => {
    const role = roles.find((r) => r.name === name);
    if (role == null) throw new Error(`Role ${name} not found`);
    return role.key;
  };
  const usernames = users.map((u) => u.username);
  const found = await client.auth.passwords.retrieve({ usernames });
  if (found.length > 0) await client.users.delete(found.map((p) => p.subject.key));
  const created = await client.users.create(
    users.map(({ name, role }) => ({ name, role: roleKey(role) })),
  );
  try {
    // A small Core hashes one password at a time, and refuses a hash that waits too
    // long.
    for (const [i, { username }] of users.entries())
      await client.auth.passwords.create({
        subject: user.resourceID(created[i].key),
        username,
        password,
      });
  } catch (err) {
    // A later run finds the users of an earlier one by username.
    await client.users.delete(created.map((u) => u.key));
    throw errors.fromUnknown(err);
  }
};
