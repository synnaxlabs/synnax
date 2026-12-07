// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { uuid } from "@synnaxlabs/x";
import { eq } from "drizzle-orm";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { schema } from "@/server/db";
import { type Memory, openMemory } from "@/server/db/testutil";
import {
  expiryFrom,
  hashSecret,
  link,
  type Machine,
  machinesFor,
  mintSecret,
  renew,
  resolve,
  setBanned,
  setChannels,
  superseded,
  TERM_MS,
  unlink,
} from "@/server/license/desktop";
import type { Signer } from "@/server/license/sign";
import {
  activationOf,
  HASH_A,
  HASH_B,
  HASH_C,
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

describe("desktop", () => {
  describe("mintSecret", () => {
    it("should mint a URL-safe secret that differs each time", () => {
      const a = mintSecret();
      const b = mintSecret();
      expect(a).toMatch(/^[A-Za-z0-9_-]{43}$/);
      expect(a).not.toBe(b);
    });
  });
  describe("hashSecret", () => {
    it("should hash the same secret to the same digest", () => {
      expect(hashSecret("s")).toBe(hashSecret("s"));
      expect(hashSecret("s")).toMatch(/^[0-9a-f]{64}$/);
      expect(hashSecret("s")).not.toBe(hashSecret("t"));
    });
  });
  describe("expiryFrom", () => {
    it("should put the expiry one term after now", () => {
      expect(expiryFrom(NOW).getTime() - NOW.getTime()).toBe(TERM_MS);
    });
  });
  describe("superseded", () => {
    const machineOf = (fingerprint: string[]): Machine => ({
      activation: activationOf(fingerprint),
      license: LICENSE,
    });
    it("should pick the machines that share any hash", () => {
      const same = machineOf([HASH_A, HASH_B]);
      const other = machineOf([HASH_C]);
      expect(superseded([same, other], [HASH_B])).toEqual([same]);
    });
    it("should pick nothing for a new machine", () => {
      expect(superseded([machineOf([HASH_A])], [HASH_C])).toEqual([]);
    });
  });
});

describe("desktop ledger", () => {
  let store: Memory;
  beforeAll(async () => {
    store = await openMemory();
  });
  beforeEach(async () => await store.clear());

  const signer = () => createHarness(store).portal.signer;
  const LATER = new Date(NOW.getTime() + 60_000);
  const STAFF = "user_staff";

  const linkMachine = async (fingerprint = [HASH_A], now = NOW) =>
    await link(store, signer(), {
      userID: "user_a",
      userName: "Ada Lovelace",
      fingerprint,
      machineName: "stand-1",
      now,
    });

  const licenseRow = async (key: string) =>
    (
      await store.query.select().from(schema.license).where(eq(schema.license.key, key))
    )[0];

  const activationRow = async (key: string) =>
    (
      await store.query
        .select()
        .from(schema.activation)
        .where(eq(schema.activation.key, key))
    )[0];

  const eventsOf = async (kind: string) =>
    (await store.query.select().from(schema.event)).filter((e) => e.kind === kind);

  describe("link", () => {
    it("should issue a one-machine license to the personal organization", async () => {
      const linked = await linkMachine();
      const [org] = await store.query.select().from(schema.organization);
      expect(org).toMatchObject({
        kind: "personal",
        name: "Ada Lovelace",
        ownerUserID: "user_a",
      });
      expect(linked.license).toMatchObject({
        organization: org.key,
        edition: "desktop",
        term: "subscription",
        nodes: 1,
        channels: 55,
        label: "stand-1",
        expiresAt: expiryFrom(NOW),
        maxVersion: null,
        issuedBy: "user_a",
        issuedAt: NOW,
        revokedAt: null,
      });
      expect(linked.activation).toMatchObject({
        license: linked.license.key,
        fingerprint: [HASH_A],
        name: "stand-1",
        renewalSecretHash: hashSecret(linked.secret),
        releasedAt: null,
      });
    });

    it("should sign a license key bound to the machine", async () => {
      const { key, license: lic } = await linkMachine([HASH_A, HASH_B]);
      expect(readKey(key)).toMatchObject({
        jti: lic.key,
        edition: "d",
        machines: 1,
        fingerprints: [HASH_A, HASH_B],
        exp: expiryFrom(NOW).getTime() / 1000,
      });
    });

    it("should record the link", async () => {
      const linked = await linkMachine();
      expect(await eventsOf("link")).toEqual([
        expect.objectContaining({
          at: NOW,
          actor: "user_a",
          organization: linked.license.organization,
          license: linked.license.key,
          activation: linked.activation.key,
          detail: { name: "stand-1", fingerprint: [HASH_A] },
        }),
      ]);
    });

    it("should replace the earlier link of a machine that logs in again", async () => {
      const first = await linkMachine([HASH_A, HASH_B]);
      const second = await linkMachine([HASH_B], LATER);
      expect(await activationRow(first.activation.key)).toMatchObject({
        releasedAt: LATER,
        renewalSecretHash: null,
      });
      expect((await licenseRow(first.license.key)).revokedAt).toEqual(LATER);
      expect(await eventsOf("unlink")).toEqual([
        expect.objectContaining({
          at: LATER,
          actor: "user_a",
          license: first.license.key,
          activation: first.activation.key,
          detail: { reason: "superseded" },
        }),
      ]);
      const machines = await machinesFor(store.query, second.license.organization);
      expect(machines.map((m) => m.activation.key)).toEqual([second.activation.key]);
    });

    it("should keep the link of a different machine", async () => {
      const first = await linkMachine([HASH_A]);
      await linkMachine([HASH_C], LATER);
      const machines = await machinesFor(store.query, first.license.organization);
      expect(machines).toHaveLength(2);
      expect(await eventsOf("unlink")).toHaveLength(0);
    });

    it("should report no previous use for a first login", async () => {
      expect((await linkMachine()).previous).toBeNull();
    });

    it("should report the user's last Desktop use before the login", async () => {
      await linkMachine([HASH_A]);
      expect((await linkMachine([HASH_C], LATER)).previous).toEqual(NOW);
    });

    it("should mint a different secret for every link", async () => {
      const first = await linkMachine([HASH_A]);
      const second = await linkMachine([HASH_C]);
      expect(first.secret).not.toBe(second.secret);
    });

    it("should issue the channel cap set for the user", async () => {
      await linkMachine([HASH_A]);
      await setChannels(store, {
        userID: "user_a",
        channels: 200,
        actor: STAFF,
        now: NOW,
      });
      const second = await linkMachine([HASH_C], LATER);
      expect(second.license.channels).toBe(200);
      expect(readKey(second.key)).toMatchObject({ channels: 200 });
    });
  });

  describe("machinesFor", () => {
    it("should list linked desktop machines, most recently seen first", async () => {
      const older = await linkMachine([HASH_A]);
      const newer = await linkMachine([HASH_C], LATER);
      const machines = await machinesFor(store.query, older.license.organization);
      expect(machines.map((m) => m.activation.key)).toEqual([
        newer.activation.key,
        older.activation.key,
      ]);
    });

    it("should leave out enterprise machines and released ones", async () => {
      const linked = await linkMachine([HASH_A]);
      const org = linked.license.organization;
      const enterprise = await createLicense(store, { organization: org });
      await createActivation(store, { license: enterprise.key, fingerprint: [HASH_B] });
      await unlink(store, {
        activationKey: linked.activation.key,
        actor: "user_a",
        now: LATER,
      });
      expect(await machinesFor(store.query, org)).toEqual([]);
    });
  });

  describe("resolve", () => {
    it("should find the machine a secret belongs to", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      expect(machine.activation.key).toBe(linked.activation.key);
      expect(machine.license.key).toBe(linked.license.key);
    });

    it("should refuse an unknown secret", async () => {
      await expect(resolve(store, mintSecret())).rejects.toMatchObject({
        status: 403,
        message: "This machine is not logged in",
        code: "unlinked",
      });
    });

    it("should refuse the secret of a superseded link", async () => {
      const first = await linkMachine([HASH_A]);
      await linkMachine([HASH_A], LATER);
      await expect(resolve(store, first.secret)).rejects.toMatchObject({
        status: 403,
        message: "This machine is not logged in",
        code: "unlinked",
      });
    });

    it("should refuse a machine whose license was revoked", async () => {
      const linked = await linkMachine();
      await store.query
        .update(schema.license)
        .set({ revokedAt: LATER })
        .where(eq(schema.license.key, linked.license.key));
      await expect(resolve(store, linked.secret)).rejects.toMatchObject({
        status: 403,
        message: "This machine was logged out. Log in again.",
        code: "unlinked",
      });
    });

    it("should refuse a machine whose seat was released", async () => {
      const linked = await linkMachine();
      await store.query
        .update(schema.activation)
        .set({ releasedAt: LATER })
        .where(eq(schema.activation.key, linked.activation.key));
      await expect(resolve(store, linked.secret)).rejects.toMatchObject({
        status: 403,
        message: "This machine was logged out. Log in again.",
        code: "unlinked",
      });
    });
  });

  describe("renew", () => {
    const RENEWED = new Date(NOW.getTime() + 20 * 24 * 60 * 60 * 1000);
    const LATER_STILL = new Date(RENEWED.getTime() + 60_000);

    it("should slide the expiry one term past now and sign a fresh key", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      const { key, license: lic } = await renew(store, signer(), {
        machine,
        now: RENEWED,
      });
      expect(lic.expiresAt).toEqual(expiryFrom(RENEWED));
      expect((await licenseRow(lic.key)).expiresAt).toEqual(expiryFrom(RENEWED));
      expect((await activationRow(linked.activation.key)).lastSeen).toEqual(RENEWED);
      expect(readKey(key)).toMatchObject({
        jti: lic.key,
        fingerprints: [HASH_A],
        exp: expiryFrom(RENEWED).getTime() / 1000,
      });
    });

    it("should record the renewal with the machine as its actor", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      await renew(store, signer(), { machine, now: RENEWED });
      expect(await eventsOf("renew")).toEqual([
        expect.objectContaining({
          at: RENEWED,
          actor: linked.activation.key,
          organization: linked.license.organization,
          license: linked.license.key,
          activation: linked.activation.key,
          detail: {},
        }),
      ]);
    });

    it("should report the owner and their last Desktop use", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      const renewed = await renew(store, signer(), { machine, now: RENEWED });
      expect(renewed.owner).toBe("user_a");
      expect(renewed.previous).toEqual(NOW);
      const again = await renew(store, signer(), { machine, now: LATER_STILL });
      expect(again.previous).toEqual(RENEWED);
    });

    it("should refuse a license with no personal owner", async () => {
      const team = await createOrganization(store, {
        kind: "team",
        clerkOrgID: "org_acme",
      });
      const lic = await createLicense(store, {
        organization: team.key,
        edition: "desktop",
      });
      const act = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        renew(store, signer(), {
          machine: { activation: act, license: lic },
          now: RENEWED,
        }),
      ).rejects.toThrow(`desktop license ${lic.key} has no personal owner`);
      expect(await eventsOf("renew")).toHaveLength(0);
    });

    it("should record nothing when signing fails", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      const failing: Signer = {
        kid: "2",
        sign: async () => {
          throw new Error("KMS unavailable");
        },
      };
      await expect(renew(store, failing, { machine, now: RENEWED })).rejects.toThrow(
        "KMS unavailable",
      );
      expect((await licenseRow(linked.license.key)).expiresAt).toEqual(
        linked.license.expiresAt,
      );
      expect((await activationRow(linked.activation.key)).lastSeen).toEqual(NOW);
      expect(await eventsOf("renew")).toHaveLength(0);
    });

    it("should give the license the channel cap set for the user", async () => {
      const linked = await linkMachine();
      await store.query
        .update(schema.organization)
        .set({ desktopChannels: 120 })
        .where(eq(schema.organization.key, linked.license.organization));
      const machine = await resolve(store, linked.secret);
      const { key, license: lic } = await renew(store, signer(), {
        machine,
        now: RENEWED,
      });
      expect(lic.channels).toBe(120);
      expect((await licenseRow(lic.key)).channels).toBe(120);
      expect(readKey(key)).toMatchObject({ channels: 120 });
    });

    it("should give the license the default cap when none is set", async () => {
      const linked = await linkMachine();
      await store.query
        .update(schema.license)
        .set({ channels: 50 })
        .where(eq(schema.license.key, linked.license.key));
      const machine = await resolve(store, linked.secret);
      const renewed = await renew(store, signer(), { machine, now: RENEWED });
      expect(renewed.license.channels).toBe(55);
      expect(await eventsOf("amend")).toEqual([
        expect.objectContaining({
          at: RENEWED,
          actor: linked.activation.key,
          license: linked.license.key,
          detail: { channels: { from: 50, to: 55 } },
        }),
      ]);
    });

    it("should amend nothing when the cap did not change", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      await renew(store, signer(), { machine, now: RENEWED });
      expect(await eventsOf("amend")).toHaveLength(0);
    });

    it("should refuse a machine unlinked after it was resolved", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      await unlink(store, {
        activationKey: linked.activation.key,
        actor: "user_a",
        now: LATER,
      });
      await expect(
        renew(store, signer(), { machine, now: RENEWED }),
      ).rejects.toMatchObject({
        status: 403,
        message: "This machine was logged out. Log in again.",
        code: "unlinked",
      });
      expect(await eventsOf("renew")).toHaveLength(0);
    });
  });

  describe("unlink", () => {
    it("should release the seat, drop the secret, and revoke the license", async () => {
      const linked = await linkMachine();
      await unlink(store, {
        activationKey: linked.activation.key,
        actor: "user_a",
        now: LATER,
      });
      expect(await activationRow(linked.activation.key)).toMatchObject({
        releasedAt: LATER,
        renewalSecretHash: null,
      });
      expect((await licenseRow(linked.license.key)).revokedAt).toEqual(LATER);
      expect(await eventsOf("unlink")).toEqual([
        expect.objectContaining({
          at: LATER,
          actor: "user_a",
          license: linked.license.key,
          activation: linked.activation.key,
          detail: {},
        }),
      ]);
    });

    it("should throw a 404 for an unknown machine", async () => {
      await expect(
        unlink(store, {
          activationKey: uuid.create(),
          actor: "user_a",
          now: NOW,
        }),
      ).rejects.toMatchObject({ status: 404, message: "Activation not found" });
    });

    it("should refuse an enterprise machine and leave its license", async () => {
      const org = await createOrganization(store, {
        kind: "team",
        clerkOrgID: "org_a",
      });
      const lic = await createLicense(store, { organization: org.key });
      const act = await createActivation(store, {
        license: lic.key,
        fingerprint: [HASH_A],
      });
      await expect(
        unlink(store, { activationKey: act.key, actor: "user_a", now: NOW }),
      ).rejects.toMatchObject({
        status: 400,
        message: "Only a Synnax Desktop machine can be logged out",
      });
      expect((await licenseRow(lic.key)).revokedAt).toBeNull();
      expect((await activationRow(act.key)).releasedAt).toBeNull();
    });
  });

  describe("setChannels", () => {
    const set = async (channels: number | null, userID = "user_a") =>
      await setChannels(store, { userID, channels, actor: STAFF, now: LATER });

    const capOf = async (org: string) =>
      (
        await store.query
          .select({ desktopChannels: schema.organization.desktopChannels })
          .from(schema.organization)
          .where(eq(schema.organization.key, org))
      )[0].desktopChannels;

    it("should store the cap and change each license that is not revoked", async () => {
      const kept = await linkMachine([HASH_A]);
      const gone = await linkMachine([HASH_C]);
      await unlink(store, {
        activationKey: gone.activation.key,
        actor: "user_a",
        now: NOW,
      });
      await set(200);
      expect(await capOf(kept.license.organization)).toBe(200);
      expect((await licenseRow(kept.license.key)).channels).toBe(200);
      expect((await licenseRow(gone.license.key)).channels).toBe(55);
    });

    it("should record the change and amend each license it changes", async () => {
      const linked = await linkMachine();
      await set(200);
      expect(await eventsOf("change_desktop_channels")).toEqual([
        expect.objectContaining({
          at: LATER,
          actor: STAFF,
          organization: linked.license.organization,
          license: null,
          detail: { from: null, to: 200 },
        }),
      ]);
      expect(await eventsOf("amend")).toEqual([
        expect.objectContaining({
          at: LATER,
          actor: STAFF,
          organization: linked.license.organization,
          license: linked.license.key,
          detail: { channels: { from: 55, to: 200 } },
        }),
      ]);
    });

    it("should allow unlimited channels", async () => {
      const linked = await linkMachine();
      await set(0);
      expect((await licenseRow(linked.license.key)).channels).toBe(0);
    });

    it("should restore the default cap", async () => {
      const linked = await linkMachine();
      await set(200);
      await set(null);
      expect(await capOf(linked.license.organization)).toBeNull();
      expect((await licenseRow(linked.license.key)).channels).toBe(55);
    });

    it("should bring a license to the cap when the cap does not change", async () => {
      const linked = await linkMachine();
      await store.query
        .update(schema.license)
        .set({ channels: 50 })
        .where(eq(schema.license.key, linked.license.key));
      await set(null);
      expect((await licenseRow(linked.license.key)).channels).toBe(55);
      expect(await eventsOf("change_desktop_channels")).toHaveLength(0);
      expect(await eventsOf("amend")).toHaveLength(1);
    });

    it("should refuse a cap that is not a whole number of at least 0", async () => {
      await linkMachine();
      for (const channels of [-1, 1.5, Number.NaN, 2 ** 31])
        await expect(set(channels)).rejects.toMatchObject({
          status: 400,
          message: "Channels must be a whole number, 0 for unlimited",
        });
      expect(await eventsOf("amend")).toHaveLength(0);
    });

    it("should throw a 404 for a user with no personal organization", async () => {
      await expect(set(200, "user_gone")).rejects.toMatchObject({
        status: 404,
        message: "Personal organization not found",
      });
    });
  });

  describe("setBanned", () => {
    const RENEWED = new Date(NOW.getTime() + 20 * 24 * 60 * 60 * 1000);
    const ban = async (banned = true, userID = "user_a", now = LATER) =>
      await setBanned(store, { userID, banned, actor: STAFF, now });

    const linkAs = async (userID: string, fingerprint: string[], now = NOW) =>
      await link(store, signer(), {
        userID,
        userName: userID,
        fingerprint,
        machineName: "stand-2",
        now,
      });

    const bannedAt = async (org: string) =>
      (
        await store.query
          .select({ bannedAt: schema.organization.bannedAt })
          .from(schema.organization)
          .where(eq(schema.organization.key, org))
      )[0].bannedAt;

    const LOGGED_OUT = {
      status: 403,
      message: "This machine was logged out. Log in again.",
      code: "unlinked",
    };

    const CONCEALED = { status: 500, message: "Internal error", code: undefined };

    it("should ban the user and record the ban", async () => {
      const linked = await linkMachine();
      await ban();
      expect(await bannedAt(linked.license.organization)).toEqual(LATER);
      expect(await eventsOf("ban")).toEqual([
        expect.objectContaining({
          at: LATER,
          actor: STAFF,
          organization: linked.license.organization,
          license: null,
          activation: null,
          detail: {},
        }),
      ]);
    });

    it("should lift the ban and record it", async () => {
      const linked = await linkMachine();
      await ban();
      await ban(false);
      expect(await bannedAt(linked.license.organization)).toBeNull();
      expect(await eventsOf("unban")).toHaveLength(1);
    });

    it("should record nothing when the ban does not change", async () => {
      const linked = await linkMachine();
      await ban(false);
      await ban();
      await ban(true, "user_a", RENEWED);
      expect(await bannedAt(linked.license.organization)).toEqual(LATER);
      expect(await eventsOf("ban")).toHaveLength(1);
      expect(await eventsOf("unban")).toHaveLength(0);
    });

    it("should leave the machines and licenses of the user as they were", async () => {
      const linked = await linkMachine();
      await ban();
      expect((await licenseRow(linked.license.key)).revokedAt).toBeNull();
      expect((await activationRow(linked.activation.key)).releasedAt).toBeNull();
      expect(await eventsOf("unlink")).toHaveLength(0);
    });

    it("should throw a 404 for a user with no personal organization", async () => {
      await expect(ban(true, "user_gone")).rejects.toMatchObject({
        status: 404,
        message: "Personal organization not found",
      });
    });

    it("should refuse a banned user's log-in as an unexpected failure", async () => {
      await linkMachine([HASH_A]);
      await ban();
      await expect(linkMachine([HASH_C], RENEWED)).rejects.toMatchObject(CONCEALED);
      expect(await eventsOf("link")).toHaveLength(1);
      expect(await store.query.select().from(schema.license)).toHaveLength(1);
    });

    it("should refuse another account's log-in on a banned user's machine", async () => {
      await linkMachine([HASH_A, HASH_B]);
      await ban();
      await expect(linkAs("user_b", [HASH_B], RENEWED)).rejects.toMatchObject(
        CONCEALED,
      );
    });

    it("should refuse a log-in on a machine the banned user logged out", async () => {
      const linked = await linkMachine([HASH_A]);
      await unlink(store, {
        activationKey: linked.activation.key,
        actor: "user_a",
        now: NOW,
      });
      await ban();
      await expect(linkAs("user_b", [HASH_A], RENEWED)).rejects.toMatchObject(
        CONCEALED,
      );
    });

    it("should let another account log in on a different machine", async () => {
      await linkMachine([HASH_A]);
      await ban();
      const other = await linkAs("user_b", [HASH_C], RENEWED);
      expect(other.license.revokedAt).toBeNull();
    });

    it("should let the user log in again once the ban is lifted", async () => {
      await linkMachine([HASH_A]);
      await ban();
      await ban(false);
      const again = await linkMachine([HASH_A], RENEWED);
      expect(again.license.revokedAt).toBeNull();
    });

    it("should log out a banned user's machine at its next renewal", async () => {
      const linked = await linkMachine();
      const machine = await resolve(store, linked.secret);
      await ban();
      await expect(
        renew(store, signer(), { machine, now: RENEWED }),
      ).rejects.toMatchObject(LOGGED_OUT);
      expect((await licenseRow(linked.license.key)).expiresAt).toEqual(expiryFrom(NOW));
      expect(await eventsOf("renew")).toHaveLength(0);
    });

    it("should log out another account's machine that a banned user linked", async () => {
      const theirs = await linkAs("user_b", [HASH_A]);
      await linkMachine([HASH_A]);
      await ban();
      const machine = await resolve(store, theirs.secret);
      await expect(
        renew(store, signer(), { machine, now: RENEWED }),
      ).rejects.toMatchObject(LOGGED_OUT);
    });

    it("should renew another account's machine that no banned user linked", async () => {
      const theirs = await linkAs("user_b", [HASH_C]);
      await linkMachine([HASH_A]);
      await ban();
      const machine = await resolve(store, theirs.secret);
      const { license: lic } = await renew(store, signer(), { machine, now: RENEWED });
      expect(lic.expiresAt).toEqual(expiryFrom(RENEWED));
    });
  });
});
