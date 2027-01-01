// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFile } from "node:fs/promises";
import path from "node:path";

import { uuid } from "@synnaxlabs/x";
import { eq, sql } from "drizzle-orm";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { schema } from "@/server/db";
import { type Memory, openMemory } from "@/server/db/testutil";
import { activate, decide, reissue, release } from "@/server/license/activate";
import type { Signer } from "@/server/license/sign";
import {
  activationOf,
  HASH_A,
  HASH_B,
  HASH_C,
  HASH_D,
  LICENSE,
  NOW,
} from "@/server/license/testutil";
import {
  createActivation,
  createHarness,
  createLicense,
  createOrganization,
  readKey,
} from "@/testutil";

describe("activate.decide", () => {
  it("should grant a seat when one is free", () => {
    expect(
      decide({ license: LICENSE, activations: [], fingerprint: [HASH_A], now: NOW }),
    ).toEqual({ ok: true });
  });

  it("should keep the seat of a machine that shares any hash", () => {
    const held = activationOf([HASH_A, HASH_B]);
    const decision = decide({
      license: LICENSE,
      activations: [held],
      fingerprint: [HASH_B, HASH_C],
      now: NOW,
    });
    expect(decision).toEqual({ ok: true, existing: held });
  });

  it("should refuse a new machine when every seat is taken", () => {
    const decision = decide({
      license: LICENSE,
      activations: [activationOf([HASH_A]), activationOf([HASH_B])],
      fingerprint: [HASH_C],
      now: NOW,
    });
    expect(decision).toEqual({ ok: false, reason: "no_seats" });
  });

  it("should not count a released seat", () => {
    const decision = decide({
      license: LICENSE,
      activations: [
        activationOf([HASH_A]),
        activationOf([HASH_B], { releasedAt: NOW }),
      ],
      fingerprint: [HASH_C],
      now: NOW,
    });
    expect(decision).toEqual({ ok: true });
  });

  it("should let a released machine reactivate as a new seat", () => {
    const decision = decide({
      license: LICENSE,
      activations: [activationOf([HASH_A], { releasedAt: NOW })],
      fingerprint: [HASH_A],
      now: NOW,
    });
    expect(decision).toEqual({ ok: true });
  });

  it("should refuse a revoked license", () => {
    expect(
      decide({
        license: { ...LICENSE, revokedAt: NOW },
        activations: [],
        fingerprint: [HASH_A],
        now: NOW,
      }),
    ).toEqual({ ok: false, reason: "revoked" });
  });
});

const MIGRATION = path.resolve(
  import.meta.dirname,
  "../../../drizzle/0007_fingerprint_scheme.sql",
);

const DESKTOP_REFUSED = {
  status: 400,
  message: "A Synnax Desktop license is managed from the Desktop app",
};

describe("activate", () => {
  let store: Memory;
  let signer: Signer;
  let org: schema.Organization;
  beforeAll(async () => {
    store = await openMemory();
    signer = createHarness(store).portal.signer;
  });
  beforeEach(async () => {
    await store.clear();
    org = await createOrganization(store, { kind: "team", clerkOrgID: "org_a" });
  });

  const events = async () => await store.query.select().from(schema.event);
  const activations = async () => await store.query.select().from(schema.activation);

  describe("activate", () => {
    it("should refuse a Synnax Desktop license", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        edition: "desktop",
      });
      await expect(
        activate(store, signer, {
          licenseKey: lic.key,
          fingerprint: [HASH_A],
          name: "Server",
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject(DESKTOP_REFUSED);
    });

    it("should grant a new machine a seat and sign its license key", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A, HASH_B],
        name: "Test stand",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      expect(result.activation).toMatchObject({
        license: lic.key,
        fingerprint: [HASH_A, HASH_B],
        name: "Test stand",
        firstSeen: NOW,
        lastSeen: NOW,
        releasedAt: null,
      });
      expect(readKey(result.key)).toEqual({
        jti: lic.key,
        iat: Math.floor(NOW.getTime() / 1000),
        exp: Math.floor(lic.expiresAt!.getTime() / 1000),
        claims_version: 1,
        organization: org.key,
        edition: "e",
        fingerprints: [HASH_A, HASH_B],
        fingerprint_scheme: 1,
        machines: 2,
        channels: 0,
        required: [],
      });
      expect(await events()).toEqual([
        expect.objectContaining({
          kind: "activate",
          at: NOW,
          actor: "user_a",
          organization: org.key,
          license: lic.key,
          activation: result.activation.key,
          detail: { fingerprint: [HASH_A, HASH_B] },
        }),
      ]);
    });

    it("should carry the ceiling and cap of the license into the key", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        term: "perpetual",
        expiresAt: null,
        maxVersion: "0.62",
        channels: 500,
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      const claims = readKey(result.key);
      expect(claims).not.toHaveProperty("exp");
      expect(claims).toMatchObject({ max_version: "0.62", channels: 500 });
    });

    it("should keep the seat of a machine that shares a host hash", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A, HASH_B],
        name: "Old name",
        firstSeen: new Date("2026-09-01T00:00:00Z"),
        lastSeen: new Date("2026-09-01T00:00:00Z"),
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_B, HASH_C],
        name: "New name",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      expect(result.activation).toMatchObject({
        key: held.key,
        fingerprint: [HASH_B, HASH_C],
        name: "New name",
        firstSeen: new Date("2026-09-01T00:00:00Z"),
        lastSeen: NOW,
      });
      expect(readKey(result.key).fingerprints).toEqual([HASH_B, HASH_C]);
      expect(await activations()).toHaveLength(1);
      expect(await events()).toEqual([
        expect.objectContaining({ kind: "activate", activation: held.key }),
      ]);
    });

    it("should count one machine for a link that carries both schemes", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 1 });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      const both = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!both.ok) throw new Error(both.reason);
      expect(both.activation).toMatchObject({
        key: held.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
      });
      expect(readKey(both.key)).toMatchObject({
        fingerprints: [HASH_B],
        fingerprint_scheme: 2,
      });
      const pbkdf2Only = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [`2:${HASH_B}`],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!pbkdf2Only.ok) throw new Error(pbkdf2Only.reason);
      expect(pbkdf2Only.activation).toMatchObject({
        key: held.key,
        fingerprint: [`2:${HASH_B}`, HASH_A],
      });
      const argonOnly = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!argonOnly.ok) throw new Error(argonOnly.reason);
      expect(argonOnly.activation.key).toBe(held.key);
      expect(await activations()).toHaveLength(1);
    });

    it("should drop the hashes of an adapter the machine no longer has", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 2 });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A, HASH_B, `2:${HASH_C}`, `2:${HASH_D}`],
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [`2:${HASH_C}`],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      expect(result.activation).toMatchObject({
        key: held.key,
        fingerprint: [`2:${HASH_C}`, HASH_A],
      });
      const other = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_B],
        name: "Other",
        actor: "user_a",
        now: NOW,
      });
      if (!other.ok) throw new Error(other.reason);
      expect(other.activation.key).not.toBe(held.key);
      expect(await activations()).toHaveLength(2);
    });

    it("should refuse a new machine when every seat is held", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 1 });
      await createActivation(store, { license: lic.key, fingerprint: [HASH_A] });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_B],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      expect(result).toEqual({ ok: false, reason: "no_seats" });
      expect(await activations()).toHaveLength(1);
      expect(await events()).toEqual([
        expect.objectContaining({
          kind: "activate_denied",
          at: NOW,
          actor: "user_a",
          organization: org.key,
          license: lic.key,
          activation: null,
          detail: { reason: "no_seats", fingerprint: [HASH_B] },
        }),
      ]);
    });

    it("should give a released seat to a new machine", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 1 });
      await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        releasedAt: NOW,
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_B],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      expect(result.ok).toBe(true);
      expect(await activations()).toHaveLength(2);
    });

    it("should seat a released machine again as a new activation", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 1 });
      const released = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        releasedAt: NOW,
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      expect(result.activation.key).not.toBe(released.key);
      expect(result.activation.releasedAt).toBeNull();
    });

    it("should refuse a revoked license and record the denial", async () => {
      const lic = await createLicense(store, { organization: org.key, revokedAt: NOW });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      expect(result).toEqual({ ok: false, reason: "revoked" });
      expect(await activations()).toHaveLength(0);
      expect(await events()).toEqual([
        expect.objectContaining({
          kind: "activate_denied",
          at: NOW,
          detail: { reason: "revoked", fingerprint: [HASH_A] },
        }),
      ]);
    });

    it("should refuse an expired subscription without a fallback", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        expiresAt: new Date(NOW.getTime() - 1000),
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      expect(result).toEqual({ ok: false, reason: "expired" });
    });

    it("should seat a machine on an expired subscription with a fallback", async () => {
      const expiresAt = new Date(NOW.getTime() - 1000);
      const lic = await createLicense(store, {
        organization: org.key,
        expiresAt,
        maxVersion: "0.60",
      });
      const result = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!result.ok) throw new Error(result.reason);
      expect(readKey(result.key)).toMatchObject({
        exp: Math.floor(expiresAt.getTime() / 1000),
        max_version: "0.60",
      });
    });

    it("should throw a 404 for an unknown license", async () => {
      await expect(
        activate(store, signer, {
          licenseKey: uuid.create(),
          fingerprint: [HASH_A],
          name: "Rig",
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject({ status: 404, message: "License not found" });
      expect(await events()).toHaveLength(0);
    });

    it("should never seat more machines than the license allows", async () => {
      const lic = await createLicense(store, { organization: org.key, nodes: 2 });
      const results = await Promise.all(
        [HASH_A, HASH_B, HASH_C].map(
          async (hash) =>
            await activate(store, signer, {
              licenseKey: lic.key,
              fingerprint: [hash],
              name: "Rig",
              actor: "user_a",
              now: NOW,
            }),
        ),
      );
      expect(results.filter((r) => r.ok)).toHaveLength(2);
      expect(results.filter((r) => !r.ok)).toEqual([{ ok: false, reason: "no_seats" }]);
      expect(await activations()).toHaveLength(2);
    });
  });

  describe("reissue", () => {
    it("should refuse a machine on a Synnax Desktop license", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        edition: "desktop",
      });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        reissue(store, signer, { activationKey: held.key, actor: "user_a", now: NOW }),
      ).rejects.toMatchObject(DESKTOP_REFUSED);
    });

    it("should sign a fresh key for a held seat and record the download", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        lastSeen: new Date("2026-09-01T00:00:00Z"),
      });
      const result = await reissue(store, signer, {
        activationKey: held.key,
        actor: "user_a",
        now: NOW,
      });
      expect(result.license.key).toBe(lic.key);
      expect(readKey(result.key)).toMatchObject({
        jti: lic.key,
        fingerprints: [HASH_A],
        iat: Math.floor(NOW.getTime() / 1000),
      });
      const [row] = await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, held.key));
      expect(row.lastSeen).toEqual(NOW);
      expect(await events()).toEqual([
        expect.objectContaining({
          kind: "download",
          at: NOW,
          actor: "user_a",
          organization: org.key,
          license: lic.key,
          activation: held.key,
          detail: {},
        }),
      ]);
    });

    it("should sign the scheme the Core last sent", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
      });
      const activated = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!activated.ok) throw new Error(activated.reason);
      expect(activated.activation).toMatchObject({
        key: held.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
        fingerprintScheme: 1,
      });
      const result = await reissue(store, signer, {
        activationKey: held.key,
        actor: "user_a",
        now: NOW,
      });
      expect(readKey(result.key)).toMatchObject({
        fingerprints: [HASH_A],
        fingerprint_scheme: 1,
      });
    });

    it("should sign scheme 2 when the Core last sent both schemes", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      const activated = await activate(store, signer, {
        licenseKey: lic.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
        name: "Rig",
        actor: "user_a",
        now: NOW,
      });
      if (!activated.ok) throw new Error(activated.reason);
      expect(activated.activation.fingerprintScheme).toBe(2);
      const result = await reissue(store, signer, {
        activationKey: held.key,
        actor: "user_a",
        now: NOW,
      });
      expect(readKey(result.key)).toMatchObject({
        fingerprints: [HASH_B],
        fingerprint_scheme: 2,
      });
    });

    it("should sign the stored scheme without reading the events", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A, `2:${HASH_B}`],
        fingerprintScheme: 2,
      });
      await store.query.insert(schema.event).values({
        at: NOW,
        kind: "activate",
        actor: "user_a",
        organization: org.key,
        license: lic.key,
        activation: held.key,
        detail: { fingerprint: [HASH_A] },
      });
      const result = await reissue(store, signer, {
        activationKey: held.key,
        actor: "user_a",
        now: NOW,
      });
      expect(readKey(result.key)).toMatchObject({
        fingerprints: [HASH_B],
        fingerprint_scheme: 2,
      });
    });

    it("should sign scheme 1 for a seat stored before the scheme column", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const key = uuid.create();
      await store.query.execute(
        sql`ALTER TABLE activation DROP COLUMN fingerprint_scheme`,
      );
      try {
        await store.query.execute(
          sql`INSERT INTO activation (key, license, fingerprint)
            VALUES (${key}, ${lic.key}, ARRAY[${HASH_A}])`,
        );
        await store.query.execute(sql.raw(await readFile(MIGRATION, "utf8")));
        const result = await reissue(store, signer, {
          activationKey: key,
          actor: "user_a",
          now: NOW,
        });
        expect(readKey(result.key)).toMatchObject({
          fingerprints: [HASH_A],
          fingerprint_scheme: 1,
        });
      } finally {
        // Later specs share the table, also when a step above fails.
        await store.query.execute(
          sql`ALTER TABLE activation
            ADD COLUMN IF NOT EXISTS fingerprint_scheme integer DEFAULT 1 NOT NULL`,
        );
      }
    });

    it("should record nothing when signing fails", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const lastSeen = new Date("2026-09-01T00:00:00Z");
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        lastSeen,
      });
      const failing: Signer = {
        kid: "2",
        algorithm: async () => "ML-DSA-87",
        sign: async () => {
          throw new Error("KMS unavailable");
        },
      };
      await expect(
        reissue(store, failing, { activationKey: held.key, actor: "user_a", now: NOW }),
      ).rejects.toThrow("KMS unavailable");
      const [row] = await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, held.key));
      expect(row.lastSeen).toEqual(lastSeen);
      expect(await events()).toHaveLength(0);
    });

    it("should throw a 404 for a released seat", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const released = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        releasedAt: NOW,
      });
      await expect(
        reissue(store, signer, {
          activationKey: released.key,
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject({ status: 404, message: "Activation not found" });
      expect(await events()).toHaveLength(0);
    });

    it("should throw a 404 for an unknown seat", async () => {
      await expect(
        reissue(store, signer, {
          activationKey: uuid.create(),
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject({ status: 404, message: "Activation not found" });
    });

    it("should throw a 400 once the license is revoked", async () => {
      const lic = await createLicense(store, { organization: org.key, revokedAt: NOW });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        reissue(store, signer, { activationKey: held.key, actor: "user_a", now: NOW }),
      ).rejects.toMatchObject({
        status: 400,
        message: "This license has been revoked.",
      });
      expect(await events()).toHaveLength(0);
    });

    it("should throw a 400 once the subscription has expired", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        expiresAt: new Date(NOW.getTime() - 1000),
      });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        reissue(store, signer, { activationKey: held.key, actor: "user_a", now: NOW }),
      ).rejects.toMatchObject({ status: 400, message: "This license has expired." });
    });
  });

  describe("release", () => {
    it("should refuse a machine on a Synnax Desktop license and keep its seat", async () => {
      const lic = await createLicense(store, {
        organization: org.key,
        edition: "desktop",
      });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        release(store, { activationKey: held.key, actor: "user_a", now: NOW }),
      ).rejects.toMatchObject(DESKTOP_REFUSED);
      const [row] = await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, held.key));
      expect(row.releasedAt).toBeNull();
    });

    it("should free the seat and record the release", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await release(store, { activationKey: held.key, actor: "user_a", now: NOW });
      const [row] = await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, held.key));
      expect(row.releasedAt).toEqual(NOW);
      expect(await events()).toEqual([
        expect.objectContaining({
          kind: "release",
          at: NOW,
          actor: "user_a",
          organization: org.key,
          license: lic.key,
          activation: held.key,
          detail: {},
        }),
      ]);
    });

    it("should do nothing for a seat already released", async () => {
      const lic = await createLicense(store, { organization: org.key });
      const releasedAt = new Date("2026-09-01T00:00:00Z");
      const held = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
        releasedAt,
      });
      await release(store, { activationKey: held.key, actor: "user_a", now: NOW });
      const [row] = await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, held.key));
      expect(row.releasedAt).toEqual(releasedAt);
      expect(await events()).toHaveLength(0);
    });

    it("should throw a 404 for an unknown seat", async () => {
      await expect(
        release(store, {
          activationKey: uuid.create(),
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject({ status: 404, message: "Activation not found" });
    });
  });
});
