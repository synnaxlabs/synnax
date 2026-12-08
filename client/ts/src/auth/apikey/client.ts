// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { binary, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { z } from "zod";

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
  let raw: Uint8Array;
  try {
    raw = binary.decodeBase64(token.slice(TOKEN_PREFIX.length), {
      alphabet: "base64url",
    });
  } catch {
    throw new InvalidTokenError("malformed API key");
  }
  if (raw.length !== TOKEN_LENGTH) throw new InvalidTokenError("malformed API key");
  return uuid.fromBytes(raw);
};

/** How long before its expiry a key is renewed, unless half its lifetime is shorter. */
export const RENEW_BEFORE = TimeSpan.days(7);

/**
 * @returns when to renew the key: once the time left is at most the shorter of
 * {@link RENEW_BEFORE} and half the key's lifetime, so a short-lived key does not renew
 * in a loop. A key that never expires is never renewed, so it returns TimeStamp.MAX.
 */
export const renewAt = (key: APIKey): TimeStamp => {
  if (key.expires.equals(TimeStamp.MAX)) return TimeStamp.MAX;
  const half = key.created.span(key.expires).div(2);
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
const createResZ = z.object({ token: z.string(), key: apiKeyZ });
const retrieveReqZ = z.object({ subjects: resource.idZ.array().optional() });
const retrieveResZ = z.object({ keys: apiKeyZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const rotateReqZ = z.object({ token: z.string() });
const emptyResZ = z.object({});

const CREATE_ENDPOINT = "/auth/api-key/create";
const RETRIEVE_ENDPOINT = "/auth/api-key/retrieve";
const DELETE_ENDPOINT = "/auth/api-key/delete";
const ROTATE_ENDPOINT = "/auth/api-key/rotate";

export interface Rotated {
  /** The token to log in with. It is the only copy of the key's new secret. */
  token: string;
  /** The rotated key. */
  key: APIKey;
}

export class Client {
  private readonly client: UnaryClient;
  private readonly token: () => string | undefined;
  private readonly onRotate: (rotated: Rotated) => Promise<void>;

  /**
   * @param token - returns the API key token that the client logs in with, if any.
   * @param onRotate - logs in with the new token after each rotation.
   */
  constructor(
    client: UnaryClient,
    token: () => string | undefined,
    onRotate: (rotated: Rotated) => Promise<void>,
  ) {
    this.client = client;
    this.token = token;
    this.onRotate = onRotate;
  }

  /**
   * Creates an API key. The returned token is the only copy of the key's secret.
   * @throws {ValidationError} when the name is empty.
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
   * Gives the API key that the client logged in with a new secret, then logs in with
   * the new token, so the old token stops working. The key lasts as long as it did
   * before, at most the Core's lifetime limit. When that login fails, the client keeps
   * the old token, which still works, and rotate throws.
   * @throws {ValidationError} when the client did not log in with an API key.
   * @throws {AuthError} when the key has expired.
   */
  async rotate(): Promise<Rotated> {
    const rotated = await this.client.send(
      ROTATE_ENDPOINT,
      { token: this.token() ?? "" },
      rotateReqZ,
      createResZ,
    );
    await this.onRotate(rotated);
    return rotated;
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
