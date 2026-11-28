// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { auth, InvalidTokenError, type Synnax, TimeStamp } from "@synnaxlabs/client";
import { errors } from "@synnaxlabs/x";

import {
  forgetLegacyAPIKey,
  retrieveAPIKey,
  retrieveLegacyAPIKey,
  saveAPIKey,
} from "@/feature/embedded/supervisor";

const NAME = "Scripts on this computer";

const recordKey = (token: string): auth.apiKey.Key | null => {
  try {
    return auth.apiKey.keyOf(token);
  } catch (e) {
    // A person can edit the keychain item.
    if (InvalidTokenError.matches(e)) return null;
    throw errors.fromUnknown(e);
  }
};

// The share of its lifetime after which the key is made again, so the scripts on this
// computer never meet an expired key, whatever the skew between the clocks.
const RENEW_AT = 0.8;

const renewAt = (k: auth.apiKey.APIKey): TimeStamp =>
  k.expires.equals(TimeStamp.MAX)
    ? TimeStamp.MAX
    : k.created.add(k.created.span(k.expires).mult(RENEW_AT));

/** An API key saved for the scripts on this computer. */
export interface Saved {
  token: string;
  /** When to make the key again, well before it expires. */
  renewAt: TimeStamp;
}

/**
 * @returns The saved API key, after it revokes the key that Synnax Desktop 1.1 saved in
 * plaintext. That key leaves the discovery file only after the revoke, so a failed
 * revoke throws and runs again on the next read.
 */
const retrieve = async (client: Synnax): Promise<string | null> => {
  const legacy = await retrieveLegacyAPIKey();
  if (legacy != null) {
    const key = recordKey(legacy);
    if (key != null) await client.auth.apiKeys.delete(key);
    await forgetLegacyAPIKey(legacy);
  }
  return await retrieveAPIKey();
};

/** @returns The new key, or null when another window changed the saved key first. */
const create = async (
  client: Synnax,
  replaces: string | null,
): Promise<Saved | null> => {
  const lifetime = await client.auth.retrieveAPIKeyLifetime();
  const { token, key } = await client.auth.apiKeys.create({
    name: NAME,
    expires: auth.apiKey.longestExpiry(lifetime),
  });
  let saved: boolean;
  try {
    saved = await saveAPIKey(token, replaces);
  } catch (e) {
    await client.auth.apiKeys.delete(key.key).catch(console.error);
    throw errors.fromUnknown(e);
  }
  if (saved) return { token, renewAt: renewAt(key) };
  await client.auth.apiKeys.delete(key.key);
  return null;
};

/**
 * Makes sure that the saved API key belongs to the caller and that the saved address is
 * that of the running Core. Creates and saves a new key when the saved one is missing,
 * has used most of its lifetime, or the Core does not know it. A new key lives as long
 * as the Core allows. Leaves a replaced key that still works to expire, so the scripts
 * that use it keep their sessions, and deletes the caller's expired keys for scripts.
 * @returns The saved API key.
 */
export const ensure = async (client: Synnax): Promise<Saved> => {
  const saved = await retrieve(client);
  const savedKey = saved == null ? null : recordKey(saved);
  const keys = await client.auth.apiKeys.retrieve();
  const record = keys.find((k) => k.key === savedKey) ?? null;
  const now = TimeStamp.now();
  // A renewal leaves the key it replaces to expire, so expired ones are deleted here.
  const expired = keys.filter((k) => k.name === NAME && !k.expires.after(now));
  const deleteExpired = async (): Promise<void> => {
    if (expired.length > 0)
      await client.auth.apiKeys.delete(...expired.map((k) => k.key));
  };
  if (saved != null && record != null && renewAt(record).after(now)) {
    if (await saveAPIKey(saved, saved)) {
      await deleteExpired();
      return { token: saved, renewAt: renewAt(record) };
    }
  } else {
    const created = await create(client, saved);
    if (created != null) {
      await deleteExpired();
      return created;
    }
  }
  // Another window changed the saved key between the read and the save.
  return await ensure(client);
};

/**
 * Deletes the saved API key, which ends every session it opened, then saves a new one.
 * @returns The new API key.
 */
export const replace = async (client: Synnax): Promise<string> => {
  const saved = await retrieve(client);
  const old = saved == null ? null : recordKey(saved);
  // The delete comes first, so a reset that fails never leaves the old key working.
  if (old != null) await client.auth.apiKeys.delete(old);
  // Another window reset the key first, so its new key is the one to use.
  return ((await create(client, saved)) ?? (await ensure(client))).token;
};

/** @returns The number of the given sessions that the given API key opened. */
export const countSessions = (sessions: auth.Session[], token: string): number => {
  const key = recordKey(token);
  return sessions.filter((s) => s.credential === key).length;
};
