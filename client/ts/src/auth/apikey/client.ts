// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { binary, TimeSpan, TimeStamp, uuid, zod } from "@synnaxlabs/x";
import * as z from "zod";

import {
  type APIKey,
  apiKeyZ,
  type Expiry,
  expiryZ,
  type Key,
  keyZ,
} from "@/auth/apikey/types.gen";
import { InvalidTokenError } from "@/errors";
import { resource } from "@/resource";

const TOKEN_PREFIX = "syk_";
/** A token holds the 16 bytes of the record key and a 32 byte secret. */
const TOKEN_LENGTH = 48;

/**
 * Returns the key of the API key record that a token belongs to.
 * @throws {InvalidTokenError} when the token is not an API key.
 */
export const keyOf = (token: string): Key => {
  if (!token.startsWith(TOKEN_PREFIX)) throw new InvalidTokenError("not an API key");
  try {
    const raw = binary.decodeBase64(token.slice(TOKEN_PREFIX.length), {
      alphabet: "base64url",
    });
    if (raw.length === TOKEN_LENGTH) return uuid.fromBytes(raw);
  } catch (e) {
    throw new InvalidTokenError("malformed API key", { cause: e });
  }
  throw new InvalidTokenError("malformed API key");
};

/**
 * How long before its expiry a key is renewed, unless half the time from its last
 * rotation to its expiry is shorter.
 */
export const RENEW_BEFORE = TimeSpan.days(7);

/**
 * @returns when to renew the key: once the time left is at most the shorter of
 * {@link RENEW_BEFORE} and half the time from its last rotation to its expiry, so a
 * short-lived key does not renew in a loop. A key that never expires is never renewed,
 * so it returns TimeStamp.MAX.
 */
export const renewAt = (key: APIKey): TimeStamp => {
  if (key.expires.equals(TimeStamp.MAX)) return TimeStamp.MAX;
  const half = key.rotated.span(key.expires).div(2);
  return key.expires.sub(half.lessThan(RENEW_BEFORE) ? half : RENEW_BEFORE);
};

export interface New {
  /** The user or rack the key logs in as. Defaults to the caller. */
  subject?: resource.ID;
  /** A label that tells the subject's keys apart. */
  name: string;
  /**
   * When the key stops logging in: a lifetime, a time, or an {@link Expiry}. Defaults
   * to the longest expiry the Core allows: its lifetime limit from now, or never when
   * it sets no limit.
   */
  expiry?: Expiry | TimeSpan | TimeStamp;
}

const resolveExpiry = (expiry: New["expiry"]): Expiry | undefined => {
  if (expiry instanceof TimeSpan) return { type: "lifetime", value: expiry };
  if (expiry instanceof TimeStamp) return { type: "at", value: expiry };
  return expiry;
};

const createReqZ = z.object({
  subject: resource.idZ.optional(),
  name: z.string(),
  expiry: expiryZ.default({ type: "longest" }),
});
const createResZ = z.object({ token: zod.sensitive(z.string()), key: apiKeyZ });
const retrieveReqZ = z.object({ subjects: resource.idZ.array().optional() });
const retrieveResZ = z.object({ keys: apiKeyZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});
const methodsResZ = z.object({ apiKeyMaxLifetime: TimeSpan.z.optional() });

const CREATE_ENDPOINT = "/auth/api-key/create";
const RETRIEVE_ENDPOINT = "/auth/api-key/retrieve";
const DELETE_ENDPOINT = "/auth/api-key/delete";
const METHODS_ENDPOINT = "/auth/methods";

export class Client {
  private readonly client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  /**
   * Creates an API key. The returned token is the only copy of the key's secret.
   * @throws {ValidationError} when the name is empty or has whitespace at an end.
   * @throws {AccessDeniedError} when the caller may not create a key for the subject.
   * @throws {NotFoundError} when the subject does not exist.
   * @throws {PathError} when a lifetime is not positive, a time is not in the future,
   * or either is past the Core's lifetime limit.
   */
  async create(key: New): Promise<{ token: string; key: APIKey }> {
    return await this.client.send(
      CREATE_ENDPOINT,
      { ...key, expiry: resolveExpiry(key.expiry) },
      createReqZ,
      createResZ,
    );
  }

  /**
   * Retrieves the Core's limit on the lifetime of a new API key.
   * @returns The limit, or null when the Core sets none.
   * @throws {Unreachable} if the Core cannot be reached.
   */
  async retrieveMaxLifetime(): Promise<TimeSpan | null> {
    const { apiKeyMaxLifetime } = await this.client.send(
      METHODS_ENDPOINT,
      {},
      z.object({}),
      methodsResZ,
    );
    if (apiKeyMaxLifetime == null || apiKeyMaxLifetime.isZero) return null;
    return apiKeyMaxLifetime;
  }

  /**
   * Lists API keys: the caller's own by default, or those of the given subjects when
   * the caller may retrieve them.
   * @throws {AccessDeniedError} when the caller may not retrieve another subject's
   * keys.
   */
  async retrieve(subjects?: resource.ID[]): Promise<APIKey[]> {
    const res = await this.client.send(
      RETRIEVE_ENDPOINT,
      { subjects },
      retrieveReqZ,
      retrieveResZ,
    );
    return res.keys;
  }

  /**
   * Deletes API keys and ends their sessions. Unknown keys are ignored.
   * @throws {AccessDeniedError} when the caller may not delete another subject's keys.
   */
  async delete(...keys: Key[]): Promise<void> {
    await this.client.send(DELETE_ENDPOINT, { keys }, deleteReqZ, emptyResZ);
  }
}
