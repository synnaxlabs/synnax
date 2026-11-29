// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import { binary, type CrudeTimeStamp, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { z } from "zod";

import { type APIKey, apiKeyZ, type Key, keyZ } from "@/auth/apikey/types.gen";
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

/** The Core's limit on the lifetime of a new key, with the clock skew to the Core. */
export interface Lifetime {
  /** The longest lifetime of a new key. */
  max: TimeSpan;
  /** How far the Core's clock runs ahead of this client's. Negative when behind. */
  skew: TimeSpan;
  /** How far off skew can be: half the round trip that measured it. */
  uncertainty: TimeSpan;
}

/**
 * Measures the skew to the Core from one request, as NTP does.
 * @param max - The longest lifetime of a new key.
 * @param sent - The local time before the request.
 * @param received - The local time after the response.
 * @param core - The Core's time in the response.
 */
export const measure = (
  max: TimeSpan,
  sent: TimeStamp,
  received: TimeStamp,
  core: TimeStamp,
): Lifetime => {
  const roundTrip = sent.span(received);
  const midpoint = sent.add(roundTrip.div(2));
  return {
    max,
    skew: new TimeSpan(core.valueOf() - midpoint.valueOf()),
    uncertainty: roundTrip.div(2),
  };
};

/**
 * @param lifetime - The Core's limit, or null when it sets none.
 * @returns The latest expiry that the Core accepts for a key created at now:
 * TimeStamp.MAX with no limit, else the Core's time plus the limit, less the
 * uncertainty of the skew.
 */
export const longestExpiry = (
  lifetime: Lifetime | null,
  now: TimeStamp = TimeStamp.now(),
): TimeStamp => {
  if (lifetime == null) return TimeStamp.MAX;
  return now.add(lifetime.skew).add(lifetime.max).sub(lifetime.uncertainty);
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
   * When the key stops logging in. Defaults to TimeStamp.MAX, which never expires. A
   * Core with a lifetime limit refuses that default: use {@link longestExpiry}.
   */
  expires?: CrudeTimeStamp;
}

const createReqZ = z.object({
  subject: resource.idZ.optional(),
  name: z.string(),
  expires: TimeStamp.z.default(TimeStamp.MAX),
});
const createResZ = z.object({ token: z.string(), key: apiKeyZ });
const retrieveReqZ = z.object({ subjects: resource.idZ.array().optional() });
const retrieveResZ = z.object({ keys: apiKeyZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });
const emptyResZ = z.object({});

const CREATE_ENDPOINT = "/auth/api-key/create";
const RETRIEVE_ENDPOINT = "/auth/api-key/retrieve";
const DELETE_ENDPOINT = "/auth/api-key/delete";

export class Client {
  private readonly client: UnaryClient;

  constructor(client: UnaryClient) {
    this.client = client;
  }

  /**
   * Creates an API key. The returned token is the only copy of the key's secret.
   * @throws {ValidationError} when the name is empty.
   * @throws {AccessDeniedError} when the caller may not create a key for the subject.
   * @throws {NotFoundError} when the subject does not exist.
   * @throws {PathError} when the expiry is not in the future, or is later than the
   * Core's lifetime limit allows.
   */
  async create(key: New): Promise<{ token: string; key: APIKey }> {
    return await this.client.send(CREATE_ENDPOINT, key, createReqZ, createResZ);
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
