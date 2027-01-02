// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  AccessDeniedError,
  type impact,
  link,
  NotFoundError,
  resource,
  secret,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import { CoreLink } from "@/platform/core-link";

/** What the delete of a link touches on this Core. */
export interface Scope {
  link: link.Link;
  /** The secret, unless something else uses it or the caller may not see it. */
  secret?: secret.Secret;
  /** The user that the other Core logs in as, if the caller may see one. */
  user?: user.User;
  /** Whether a person can log in as the user, with a password or a provider account. */
  isUserPersonal: boolean;
  /** Another link that still keeps backups of the other Core, which it needs. */
  sharer?: link.Link;
  /** The backups of the other Core here that no link needs without this one. */
  backups: link.backup.Backup[];
}

/** Returns undefined for a record that the caller may not see, which then stays. */
const unlessDenied = async <T>(read: Promise<T>): Promise<T | undefined> => {
  try {
    return await read;
  } catch (e) {
    if (AccessDeniedError.matches(e)) return undefined;
    throw errors.fromUnknown(e);
  }
};

const planBlockers = async (
  client: Synnax,
  record: resource.ID,
): Promise<impact.Entry[]> => {
  const { entries } = await client.impact.plan({ type: "delete", records: [record] });
  return entries.filter(({ effect }) => effect === "restrict");
};

/** Whether a person can log in as the user, also when the caller may not know it. */
const isPersonal = async (client: Synnax, subject: resource.ID): Promise<boolean> => {
  try {
    const [passwords, accounts] = await Promise.all([
      client.auth.passwords.retrieve({ subjects: [subject] }),
      client.auth.oidc.retrieve([subject]),
    ]);
    return passwords.length + accounts.length > 0;
  } catch (e) {
    if (AccessDeniedError.matches(e)) return true;
    throw errors.fromUnknown(e);
  }
};

const retrieveUser = async (
  client: Synnax,
  { route }: link.Link,
): Promise<Pick<Scope, "user" | "isUserPersonal">> => {
  const { user: key } = route;
  if (key == null) return { isUserPersonal: false };
  const [holder, isUserPersonal] = await Promise.all([
    unlessDenied(client.users.retrieve({ key })),
    isPersonal(client, user.resourceID(key)),
  ]);
  return { user: holder, isUserPersonal };
};

/** Whether a record other than the link uses its secret. */
const isSecretShared = async (client: Synnax, held: link.Link): Promise<boolean> => {
  try {
    const holders = await planBlockers(client, secret.resourceID(held.secret));
    const id = link.resourceID(held.key);
    return holders.some(({ record }) => !resource.idsEqual(record, id));
  } catch (e) {
    // The caller may not see what uses the secret.
    if (AccessDeniedError.matches(e)) return true;
    throw errors.fromUnknown(e);
  }
};

const retrieveBackups = async (
  client: Synnax,
  { status }: link.Link,
): Promise<link.backup.Backup[]> => {
  const cluster = status?.details.cluster;
  if (cluster == null) return [];
  const all = (await unlessDenied(client.links.backups.retrieve())) ?? [];
  return all.filter(({ core }) => core === cluster);
};

/** Reads what the delete of the link with the key touches. It changes nothing. */
export const retrieveScope = async (client: Synnax, key: link.Key): Promise<Scope> => {
  const links = await client.links.retrieve({ includeStatus: true });
  const deleted = links.find((l) => l.key === key);
  if (deleted == null) throw new NotFoundError(`link ${key} not found`);
  const [sharer] = CoreLink.findSharers(links, deleted);
  const [stored, keepsSecret, backups, userScope] = await Promise.all([
    unlessDenied(client.secrets.retrieve(deleted.secret)),
    isSecretShared(client, deleted),
    sharer == null ? retrieveBackups(client, deleted) : [],
    retrieveUser(client, deleted),
  ]);
  return {
    link: deleted,
    secret: keepsSecret ? undefined : stored,
    backups,
    sharer,
    ...userScope,
  };
};

export interface RemoveParams extends Pick<Scope, "link" | "secret"> {
  /** The user to delete with the link. */
  user?: user.Key;
  /** The backups of the other Core to delete after the link. */
  backups: link.backup.Backup[];
}

/**
 * Deletes a link with its secret and the user in one write, then the backups. The Core
 * refuses the write when a record that is not in params uses one of them. The link goes
 * first, because it makes a new backup when the newest one goes.
 */
export const remove = async (client: Synnax, params: RemoveParams): Promise<void> => {
  const records = [link.resourceID(params.link.key)];
  if (params.user != null) records.push(user.resourceID(params.user));
  if (params.secret != null) records.push(secret.resourceID(params.secret.key));
  await client.impact.apply({ type: "delete", records });
  if (params.backups.length > 0) await client.links.backups.delete(params.backups);
};
