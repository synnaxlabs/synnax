// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { binary, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { apiKey } from "@/auth/apikey";
import { InvalidCredentialsError, InvalidTokenError } from "@/index";
import { createTestAuthClient, createTestClient } from "@/testutil";

// The Core and the client read separate clocks, so allow a second between them.
const expectLifetime = (expires: TimeStamp, before: TimeStamp, lifetime: TimeSpan) => {
  expect(expires.afterEq(before.add(lifetime).sub(TimeSpan.SECOND))).toBe(true);
  expect(expires.beforeEq(TimeStamp.now().add(lifetime).add(TimeSpan.SECOND))).toBe(
    true,
  );
};

describe("apiKey", () => {
  describe("renewAt", () => {
    const created = TimeStamp.seconds(1_000_000);
    const key = (lifetime: TimeSpan | null): apiKey.APIKey => ({
      key: "00000000-0000-0000-0000-000000000000",
      subject: { type: "user", key: "u" },
      name: "k",
      created,
      expires: lifetime == null ? TimeStamp.MAX : created.add(lifetime),
    });

    it("should never renew a key that never expires", () => {
      expect(apiKey.renewAt(key(null)).equals(TimeStamp.MAX)).toBe(true);
    });

    it("should renew a long-lived key a week before it expires", () => {
      expect(
        apiKey.renewAt(key(TimeSpan.days(30))).equals(created.add(TimeSpan.days(23))),
      ).toBe(true);
    });

    it("should renew a short-lived key halfway through its lifetime", () => {
      expect(
        apiKey.renewAt(key(TimeSpan.hours(2))).equals(created.add(TimeSpan.hours(1))),
      ).toBe(true);
    });
  });

  it("should create a key, log in with it, list it, and delete it", async () => {
    const owner = createTestClient().auth;
    const { token, key } = await owner.apiKeys.create({ name: "spec" });
    expect(token.startsWith("syk_")).toBe(true);
    expect(key.name).toEqual("spec");
    expect(key.subject).toEqual(owner.subject);
    const keyed = createTestAuthClient({ apiKey: token });
    await keyed.sessions.retrieve();
    expect(keyed.session?.credential).toEqual(key.key);
    expect(keyed.subject).toEqual(owner.subject);
    expect((await owner.apiKeys.retrieve()).map((k) => k.key)).toContain(key.key);
    await owner.apiKeys.delete(key.key);
    expect((await owner.apiKeys.retrieve()).map((k) => k.key)).not.toContain(key.key);
  });

  it("should read the record key from a token", async () => {
    const owner = createTestClient().auth;
    const { token, key } = await owner.apiKeys.create({ name: "id" });
    expect(apiKey.keyOf(token)).toEqual(key.key);
    await owner.apiKeys.delete(key.key);
  });

  it("should refuse a token that is not an API key", () => {
    expect(() => apiKey.keyOf("sys_abc")).toThrow(
      new InvalidTokenError("not an API key"),
    );
  });

  it("should refuse an API key of the wrong length", () => {
    expect(() => apiKey.keyOf("syk_c2hvcnQ")).toThrow(
      new InvalidTokenError("malformed API key"),
    );
  });

  it("should refuse an API key that is not base64", () => {
    expect(() => apiKey.keyOf("syk_!!!")).toThrow(
      new InvalidTokenError("malformed API key"),
    );
  });

  it("should refuse an API key whose record key is not a UUID", () => {
    const raw = new Uint8Array(48);
    raw[0] = 1;
    const token = `syk_${binary.encodeBase64(raw, { alphabet: "base64url" })}`;
    expect(() => apiKey.keyOf(token)).toThrow(
      new InvalidTokenError("malformed API key"),
    );
    let err: unknown;
    try {
      apiKey.keyOf(token);
    } catch (e) {
      err = e;
    }
    expect((err as Error).cause).toBeInstanceOf(TypeError);
  });

  it("should fail the next request of a client whose key was deleted", async () => {
    const owner = createTestClient().auth;
    const { token, key } = await owner.apiKeys.create({ name: "deleted" });
    const keyed = createTestAuthClient({ apiKey: token });
    await keyed.sessions.retrieve();
    await owner.apiKeys.delete(key.key);
    await expect(keyed.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
  });

  describe("expiry", () => {
    it("should create a key that never expires by default", async () => {
      const owner = createTestClient().auth;
      const { key } = await owner.apiKeys.create({ name: "never" });
      expect(key.expires.equals(TimeStamp.MAX)).toBe(true);
      await owner.apiKeys.delete(key.key);
    });

    it("should create a key that ends after a lifetime", async () => {
      const owner = createTestClient().auth;
      const before = TimeStamp.now();
      const { key } = await owner.apiKeys.create({
        name: "lifetime",
        expiry: { type: "lifetime", value: TimeSpan.days(90) },
      });
      expectLifetime(key.expires, before, TimeSpan.days(90));
      await owner.apiKeys.delete(key.key);
    });

    it("should create a key that ends at a time", async () => {
      const owner = createTestClient().auth;
      const expires = TimeStamp.now().add(TimeSpan.days(90));
      const { key } = await owner.apiKeys.create({
        name: "expiring",
        expiry: { type: "at", value: expires },
      });
      expect(key.expires.equals(expires)).toBe(true);
      const [retrieved] = (await owner.apiKeys.retrieve()).filter(
        (k) => k.key === key.key,
      );
      expect(retrieved.expires.equals(expires)).toBe(true);
      await owner.apiKeys.delete(key.key);
    });

    it("should take a lifetime or a time as the expiry", async () => {
      const owner = createTestClient().auth;
      const before = TimeStamp.now();
      const { key: lived } = await owner.apiKeys.create({
        name: "lifetime",
        expiry: TimeSpan.days(30),
      });
      expectLifetime(lived.expires, before, TimeSpan.days(30));
      const expires = TimeStamp.now().add(TimeSpan.days(30));
      const { key: timed } = await owner.apiKeys.create({
        name: "at",
        expiry: expires,
      });
      expect(timed.expires.equals(expires)).toBe(true);
      await owner.apiKeys.delete(lived.key, timed.key);
    });

    it("should refuse an expiry in the past", async () => {
      const owner = createTestClient().auth;
      await expect(
        owner.apiKeys.create({
          name: "past",
          expiry: { type: "at", value: TimeStamp.now().sub(TimeSpan.SECOND) },
        }),
      ).rejects.toThrow("expiry.value: must be in the future");
    });

    it("should fail the next request of a client whose key expired", async () => {
      const owner = createTestClient().auth;
      const { token, key } = await owner.apiKeys.create({
        name: "short",
        expiry: { type: "lifetime", value: TimeSpan.seconds(1) },
      });
      const keyed = createTestAuthClient({ apiKey: token });
      await keyed.sessions.retrieve();
      await sleep.sleep(TimeSpan.milliseconds(1500));
      await expect(keyed.sessions.retrieve()).rejects.toThrow(InvalidCredentialsError);
      await owner.apiKeys.delete(key.key);
    });
  });

  describe("retrieveMaxLifetime", () => {
    it("should return null when the Core sets no limit", async () => {
      expect(await createTestClient().auth.apiKeys.retrieveMaxLifetime()).toBeNull();
    });

    // answers the methods request as a Core with the given limit does
    const createLimitedClient = (maxLifetime: TimeSpan): apiKey.Client =>
      new apiKey.Client({
        use: () => {},
        send: async (_, __, ___, resSchema) =>
          resSchema.parse({
            methods: ["api_key"],
            providers: [],
            apiKeyMaxLifetime: Number(maxLifetime.valueOf()),
          }),
      });

    it("should return the limit", async () => {
      const lifetime = await createLimitedClient(
        TimeSpan.days(30),
      ).retrieveMaxLifetime();
      expect(lifetime?.equals(TimeSpan.days(30))).toBe(true);
    });

    it("should return null for a zero limit", async () => {
      expect(await createLimitedClient(TimeSpan.ZERO).retrieveMaxLifetime()).toBeNull();
    });
  });
});
