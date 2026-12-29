// Copyright 2026 Synnax Labs, Inc.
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
  resource,
  secret,
  type Synnax,
  user,
} from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

/** What the delete of a link touches on this Core. */
export interface Scope {
  link: link.Link;
  /** The secret of the link, unless something else uses it or the caller may not see it. */
  secret?: secret.Secret;
  /** The user that the other Core logs in as, if there is one that the caller may see. */
  user?: user.User;
  /** Whether a person can log in as the user, with a password or a provider account. */
  isUserPersonal: boolean;
  /** The records that use the link, which the Core does not delete it under. */
  blockers: impact.Entry[];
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

/** Reads what the delete of the link with the key touches. It changes nothing. */
export const retrieveScope = async (client: Synnax, key: link.Key): Promise<Scope> => {
  const deleted = await client.links.retrieve({ key });
  const [stored, keepsSecret, blockers, userScope] = await Promise.all([
    unlessDenied(client.secrets.retrieve(deleted.secret)),
    isSecretShared(client, deleted),
    planBlockers(client, link.resourceID(key)),
    retrieveUser(client, deleted),
  ]);
  return {
    link: deleted,
    secret: keepsSecret ? undefined : stored,
    blockers,
    ...userScope,
  };
};

export interface RemoveParams extends Pick<Scope, "link" | "secret" | "blockers"> {
  /** The user to delete with the link. */
  user?: user.Key;
}

/**
 * Deletes a link with its secret, the user, and the blockers in one write. The Core
 * refuses all of it when a record that is not in params uses one of them.
 */
export const remove = async (client: Synnax, params: RemoveParams): Promise<void> => {
  const records = [link.resourceID(params.link.key)];
  if (params.user != null) records.push(user.resourceID(params.user));
  if (params.secret != null) records.push(secret.resourceID(params.secret.key));
  await client.impact.apply(
    { type: "delete", records },
    { picks: params.blockers.map(({ record }) => ({ record, effect: "delete" })) },
  );
};
