// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { link, type secret, type Synnax, user } from "@synnaxlabs/client";
import { createTestUser, testCoreAddress } from "@synnaxlabs/client/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";

const createSecret = async (
  client: Synnax,
  name: string,
  value = "key",
): Promise<secret.Key> => {
  const { key } = await client.secrets.create({
    name: `${name} API key`,
    source: "stored",
    value,
  });
  return key;
};

/** Creates a link. A Core without a name makes none, and the specs start with one. */
const createLink = async (client: Synnax, l: link.New): Promise<link.Link> => {
  await client.core.rename("Core B");
  return await client.links.create(l);
};

/** Creates a link that never connects, with a secret that deleteMade finds. */
export const createIdleLink = async (
  client: Synnax,
  name: string,
): Promise<link.Link> =>
  await createLink(client, {
    name,
    route: { type: "dial", address: { host: "central.example.com" } },
    secret: await createSecret(client, name),
  });

/**
 * Links the Core to itself, so it is also the other Core.
 * @param role - The name of the role that the user of the link has there.
 */
export const createLinkToItself = async (
  client: Synnax,
  name: string,
  role = "Engineer",
): Promise<link.Link> => {
  const [{ key: roleKey }] = await client.access.roles.retrieve({
    where: { name: { eq: role } },
  });
  const { user: visitor } = await createTestUser(client, { role: roleKey });
  const { token } = await client.auth.apiKeys.create({
    name: "Link",
    subject: user.resourceID(visitor.key),
  });
  return await createLink(client, {
    name,
    route: {
      type: "dial",
      address: testCoreAddress(),
      transport: { type: "plaintext" },
    },
    secret: await createSecret(client, name, token),
  });
};

/** Waits until the link is up, and returns it with its status. */
export const awaitConnected = async (
  client: Synnax,
  key: link.Key,
): Promise<link.Link> =>
  await waitFor(async () => {
    const held = await client.links.retrieve({ key, includeStatus: true });
    if (held.status?.details.state !== "connected")
      throw new Error(`link ${held.name} is not connected`);
    return held;
  });

export interface MadeBackups {
  cluster: string;
  /** Every backup that the Core has. */
  all: link.backup.Backup[];
}

/** Lets the Core make one backup of itself over a new link, and then no more. */
export const createBackup = async (
  client: Synnax,
  name: string,
): Promise<MadeBackups> => {
  const { key } = await createLinkToItself(client, name, "Viewer with backups");
  const { status } = await awaitConnected(client, key);
  const cluster = status?.details.cluster;
  if (cluster == null) throw new Error("the link knows no cluster");
  const { length } = await client.links.backups.retrieve();
  await client.links.dispatch(
    key,
    link.set({
      path: ["backups"],
      value: { interval: TimeSpan.days(1), keep: length + 5 },
    }),
  );
  const all = await waitFor(async () => {
    const backups = await client.links.backups.retrieve();
    if (backups.length === 0) throw new Error("no backup yet");
    return backups;
  });
  await client.links.dispatch(key, link.set({ path: ["backups"], value: null }));
  return { cluster, all };
};

/**
 * Creates a link that waits for the other Core to connect, once it has its status. The
 * Core writes that status only once, so a spec can write its own over it.
 */
export const createWaitingLink = async (
  client: Synnax,
  name: string,
): Promise<link.Link> => {
  const [role] = await client.access.roles.retrieve({
    where: { name: { eq: "Viewer" } },
  });
  const { key: user } = await client.users.create({ name, role: role.key });
  const { key } = await client.links.create({
    name,
    route: { type: "answer", user },
    secret: await createSecret(client, name),
  });
  return await waitFor(async () => {
    const created = await client.links.retrieve({ key, includeStatus: true });
    if (created.status == null) throw new Error(`link ${name} has no status yet`);
    return created;
  });
};

/** What connecting two Cores makes. */
export interface Made {
  links: link.Link[];
  secrets: secret.Secret[];
  users: user.User[];
}

/** Retrieves what connecting Cores of the given names made on the Core of client. */
export const retrieveMade = async (client: Synnax, names: string[]): Promise<Made> => {
  const [links, secrets, users] = await Promise.all([
    client.links.retrieve({}),
    client.secrets.retrieve({}),
    client.users.retrieve({}),
  ]);
  return {
    links: links.filter((l) => names.includes(l.name)),
    secrets: secrets.filter((s) => names.some((n) => s.name === `${n} API key`)),
    users: users.filter((u) => names.includes(u.name)),
  };
};

/** Deletes what connecting Cores of the given names made on the Core of client. */
export const deleteMade = async (client: Synnax, names: string[]): Promise<void> => {
  const { links, secrets, users } = await retrieveMade(client, names);
  // A Core keeps the secret and the user of a link.
  await client.links.delete(links.map((l) => l.key));
  await client.secrets.delete(secrets.map((s) => s.key));
  await client.users.delete(users.map((u) => u.key));
};
