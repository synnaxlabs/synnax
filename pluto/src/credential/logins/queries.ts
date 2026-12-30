// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type auth, TimeStamp, user } from "@synnaxlabs/client";

import { Flux } from "@/flux";

/** What a user can log in with. */
export interface Logins {
  /** The username of the user's password, undefined when the user has no password. */
  username?: string;
  /** The linked provider accounts. */
  links: auth.oidc.Link[];
  /** Whether the user holds an API key that has not expired. */
  apiKey: boolean;
  /** Whether the user holds an invite that has not expired. */
  invited: boolean;
}

/**
 * Reads the logins of every user the caller can see, by user key. One read serves a
 * whole list. It has no live updates, so refresh it after a change.
 */
export const { useResult, useInvalidate, useRefresh } = Flux.createRetrieve<
  Record<string, never>,
  Record<user.Key, Logins>
>({
  name: "logins",
  retrieve: async ({ client }) => {
    const users = await client.users.retrieve({});
    const subjects = users.map(({ key }) => user.resourceID(key));
    // An empty list of subjects means the caller, not nobody.
    if (subjects.length === 0) return {};
    const [passwords, links, apiKeys, invites] = await Promise.all([
      client.auth.passwords.retrieve({ subjects }),
      client.auth.oidc.retrieve(subjects),
      client.auth.apiKeys.retrieve(subjects),
      client.auth.oidc.invites.retrieve(subjects),
    ]);
    const now = TimeStamp.now();
    const logins: Record<user.Key, Logins> = Object.fromEntries(
      users.map(({ key }) => [key, { links: [], apiKey: false, invited: false }]),
    );
    passwords.forEach(({ subject, username }) => {
      logins[subject.key].username = username;
    });
    links.forEach((link) => logins[link.user].links.push(link));
    apiKeys.forEach(({ subject, expires }) => {
      if (expires.after(now)) logins[subject.key].apiKey = true;
    });
    invites.forEach(({ user: key, expiry }) => {
      if (expiry.after(now)) logins[key].invited = true;
    });
    return logins;
  },
});
