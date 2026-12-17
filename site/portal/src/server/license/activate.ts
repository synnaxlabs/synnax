// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { and, desc, eq } from "drizzle-orm";

import { schema, type Store } from "@/server/db";
import { badRequest, notFound } from "@/server/errors";
import { build } from "@/server/license/claims";
import { type Denial, DENIAL_MESSAGES, deny } from "@/server/license/deny";
import { refresh, scheme } from "@/server/license/fingerprint";
import { sign, type Signer } from "@/server/license/sign";

/**
 * requireEnterprise throws a 400 when `lic` is a Synnax Desktop license. Only the
 * Desktop app activates, renews, and releases those.
 */
export const requireEnterprise = (lic: schema.License): void => {
  if (lic.edition === "desktop")
    throw badRequest("A Synnax Desktop license is managed from the Desktop app");
};

export type Decision =
  { ok: true; existing?: schema.Activation } | { ok: false; reason: Denial };

export interface DecideArgs {
  license: schema.License;
  activations: schema.Activation[];
  fingerprint: string[];
  now: Date;
}

/**
 * decide applies the seat rules to an activation request. A machine that already
 * holds a seat, found by any shared host hash of either scheme, keeps it.
 */
export const decide = ({
  license,
  activations,
  fingerprint,
  now,
}: DecideArgs): Decision => {
  const denial = deny(license, now);
  if (denial != null) return { ok: false, reason: denial };
  const active = activations.filter((a) => a.releasedAt == null);
  const existing = active.find((a) =>
    a.fingerprint.some((h) => fingerprint.includes(h)),
  );
  if (existing != null) return { ok: true, existing };
  if (active.length >= license.nodes) return { ok: false, reason: "no_seats" };
  return { ok: true };
};

export interface ActivateArgs {
  licenseKey: string;
  fingerprint: string[];
  name: string;
  actor: string;
  now: Date;
}

export type Result =
  | { ok: true; activation: schema.Activation; key: string }
  | { ok: false; reason: Denial };

/**
 * activate grants or refreshes a seat for a machine and signs its license key. A held
 * seat stores the request's hashes, as {@link refresh} returns them. The seat check and
 * the ledger write run in one transaction under a row lock on the license, so
 * concurrent requests cannot oversubscribe it. A denial is recorded as an event and
 * returned, not thrown.
 */
export const activate = async (
  store: Store,
  signer: Signer,
  { licenseKey, fingerprint, name, actor, now }: ActivateArgs,
): Promise<Result> =>
  await store.transact(async (tx) => {
    const [lic] = await tx
      .select()
      .from(schema.license)
      .where(eq(schema.license.key, licenseKey))
      .for("update");
    if (lic == null) throw notFound("License");
    requireEnterprise(lic);
    const activations = await tx
      .select()
      .from(schema.activation)
      .where(eq(schema.activation.license, licenseKey));
    const decision = decide({ license: lic, activations, fingerprint, now });
    if (!decision.ok) {
      await tx.insert(schema.event).values({
        at: now,
        kind: "activate_denied",
        actor,
        organization: lic.organization,
        license: lic.key,
        detail: { reason: decision.reason, fingerprint },
      });
      return decision;
    }
    const [act] =
      decision.existing == null
        ? await tx
            .insert(schema.activation)
            .values({
              license: lic.key,
              fingerprint,
              name,
              firstSeen: now,
              lastSeen: now,
            })
            .returning()
        : await tx
            .update(schema.activation)
            .set({
              lastSeen: now,
              name,
              fingerprint: refresh(decision.existing.fingerprint, fingerprint),
            })
            .where(eq(schema.activation.key, decision.existing.key))
            .returning();
    await tx.insert(schema.event).values({
      at: now,
      kind: "activate",
      actor,
      organization: lic.organization,
      license: lic.key,
      activation: act.key,
      detail: { fingerprint },
    });
    const signed = await sign(signer, build({ license: lic, fingerprint, now }));
    return { ok: true, activation: act, key: signed };
  });

export interface ReissueArgs {
  activationKey: string;
  actor: string;
  now: Date;
}

/**
 * reissue signs a fresh license key for a machine that already holds a seat, for a
 * download after the activation page has been left. Throws when the seat was released
 * or the license no longer activates.
 */
export const reissue = async (
  store: Store,
  signer: Signer,
  { activationKey, actor, now }: ReissueArgs,
): Promise<{ license: schema.License; key: string }> => {
  const [row] = await store.query
    .select({ activation: schema.activation, license: schema.license })
    .from(schema.activation)
    .innerJoin(schema.license, eq(schema.activation.license, schema.license.key))
    .where(eq(schema.activation.key, activationKey));
  if (row == null || row.activation.releasedAt != null) throw notFound("Activation");
  requireEnterprise(row.license);
  const decision = decide({
    license: row.license,
    activations: [row.activation],
    fingerprint: row.activation.fingerprint,
    now,
  });
  if (!decision.ok) throw badRequest(DENIAL_MESSAGES[decision.reason]);
  const signed = await sign(
    signer,
    build({
      license: row.license,
      fingerprint: row.activation.fingerprint,
      scheme: await lastScheme(store, row.activation),
      now,
    }),
  );
  await store.query
    .update(schema.activation)
    .set({ lastSeen: now })
    .where(eq(schema.activation.key, activationKey));
  await store.query.insert(schema.event).values({
    at: now,
    kind: "download",
    actor,
    organization: row.license.organization,
    license: row.license.key,
    activation: activationKey,
    detail: {},
  });
  return { license: row.license, key: signed };
};

/**
 * lastScheme returns the scheme of the key the machine's Core got at its last
 * activation. A seat stores the hashes of both schemes after a request with one, so
 * the stored hashes alone do not show it.
 */
const lastScheme = async (
  store: Store,
  activation: schema.Activation,
): Promise<number> => {
  const [last] = await store.query
    .select({ detail: schema.event.detail })
    .from(schema.event)
    .where(
      and(
        eq(schema.event.license, activation.license),
        eq(schema.event.activation, activation.key),
        eq(schema.event.kind, "activate"),
      ),
    )
    .orderBy(desc(schema.event.key))
    .limit(1);
  const sent = (last?.detail as { fingerprint?: string[] } | undefined)?.fingerprint;
  return scheme(sent ?? activation.fingerprint);
};

export interface ReleaseArgs {
  activationKey: string;
  actor: string;
  now: Date;
}

/** release frees a machine's seat so another machine, or the same one, can activate. */
export const release = async (
  store: Store,
  { activationKey, actor, now }: ReleaseArgs,
): Promise<void> => {
  const [row] = await store.query
    .select({ activation: schema.activation, license: schema.license })
    .from(schema.activation)
    .innerJoin(schema.license, eq(schema.activation.license, schema.license.key))
    .where(eq(schema.activation.key, activationKey));
  if (row == null) throw notFound("Activation");
  requireEnterprise(row.license);
  if (row.activation.releasedAt != null) return;
  await store.query
    .update(schema.activation)
    .set({ releasedAt: now })
    .where(eq(schema.activation.key, activationKey));
  await store.query.insert(schema.event).values({
    at: now,
    kind: "release",
    actor,
    organization: row.license.organization,
    license: row.license.key,
    activation: activationKey,
    detail: {},
  });
};
