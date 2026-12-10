// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// This file imports no packages, so the deploy job can run it from the workflow's
// commit on a ref of any age.

const COMPARE_URL = "https://api.github.com/repos/synnaxlabs/synnax/compare";
const VERCEL_URL = "https://api.vercel.com";

/** The deployment that a host serves now. */
export interface Served {
  /** The docs version it describes, such as `0.62` or `next`. */
  version: string;
  /** The commit it builds. */
  commit: string;
}

/** A deployment about to replace what its host serves. */
export interface Target {
  /** The docs version it builds. */
  version: string;
  /** The ref it builds, such as `release/0.62`. */
  ref: string;
  /** The commit it checked out from the ref. */
  commit: string;
  /** The host it serves. */
  host: string;
  /** The ref that builds each train with a site that is not frozen, from the plan. */
  refs: Record<string, string>;
}

export interface Lookups {
  /**
   * Returns the deployment that a host serves now, or null if the host serves none or
   * its deployment records no version or commit.
   */
  served: (host: string) => Promise<Served | null>;
  /** Returns whether a ref exists and holds every commit of another ref. */
  holds: (ref: string, base: string) => Promise<boolean>;
}

/**
 * Returns why a deployment would remove pages that its host serves now, or null if it
 * would not. A deployment of the same version must hold the served commit. A deployment
 * of another version, such as a new train that takes the root, moves the served train
 * to its own host, so the ref that builds that train must hold the commit. A served
 * train with no ref fails, because a plan made before that train shipped would replace
 * it with an older one. Only a frozen train's own host serves it, and only that train
 * deploys there.
 */
export const check = async (
  { version, ref, commit, host, refs }: Target,
  { served: read, holds }: Lookups,
): Promise<string | null> => {
  const served = await read(host);
  if (served == null) return null;
  const remedy = "Deploy a ref that holds it, or set force to replace it";
  if (served.version === version) {
    if (await holds(commit, served.commit)) return null;
    return `${version} at ${ref} lacks ${served.commit}, which ${host} serves now. ${remedy}`;
  }
  const moved = refs[served.version];
  if (moved == null)
    return (
      `${host} serves ${served.version}, which this plan does not know, such as a ` +
      `train that shipped after the plan. Dispatch the deploy again, or set force to ` +
      `replace it`
    );
  if (await holds(moved, served.commit)) return null;
  return (
    `${served.version} at ${moved} lacks ${served.commit}, which ${host} serves now, ` +
    `and ${version} moves ${served.version} to its own host. ${remedy}`
  );
};

const text = (value: unknown): string | null =>
  typeof value === "string" && value !== "" ? value : null;

export interface ServedOptions {
  /** A Vercel token that can read the team's deployments. */
  token: string;
  /** The Vercel team that owns the hosts. */
  team: string;
  fetch?: typeof fetch;
}

/**
 * Creates a served lookup that reads the Vercel API. It reads the `docsVersion` and
 * `docsCommit` that the deploy workflow records on each deployment.
 */
export const createServed =
  ({
    token,
    team,
    fetch: fetcher = globalThis.fetch,
  }: ServedOptions): Lookups["served"] =>
  async (host) => {
    const vercel = async (path: string): Promise<Response> =>
      await fetcher(`${VERCEL_URL}${path}?teamId=${team}`, {
        headers: { Authorization: `Bearer ${token}` },
      });
    const alias = await vercel(`/v4/aliases/${host}`);
    // The alias API answers 404 when a host serves nothing yet.
    if (alias.status === 404) return null;
    if (!alias.ok) throw new Error(`Vercel alias API returned ${alias.status}`);
    const { deploymentId } = (await alias.json()) as { deploymentId?: unknown };
    const id = text(deploymentId);
    if (id == null) return null;
    const deployment = await vercel(`/v13/deployments/${id}`);
    if (!deployment.ok)
      throw new Error(`Vercel deployment API returned ${deployment.status}`);
    const { meta } = (await deployment.json()) as {
      meta?: { docsVersion?: unknown; docsCommit?: unknown } | null;
    };
    const version = text(meta?.docsVersion);
    const commit = text(meta?.docsCommit);
    return version == null || commit == null ? null : { version, commit };
  };

export interface HoldsOptions {
  /** A GitHub token, which raises the rate limit. */
  token?: string;
  fetch?: typeof fetch;
}

/** Creates a holds lookup that reads the GitHub compare API. */
export const createHolds =
  ({ token, fetch: fetcher = globalThis.fetch }: HoldsOptions = {}): Lookups["holds"] =>
  async (ref, base) => {
    const headers: Record<string, string> = { Accept: "application/vnd.github+json" };
    if (token != null && token !== "") headers.Authorization = `Bearer ${token}`;
    const url = `${COMPARE_URL}/${base}...${ref}?per_page=1`;
    const response = await fetcher(url, { headers });
    // The compare API answers 404 when a ref does not exist.
    if (response.status === 404) return false;
    if (!response.ok) throw new Error(`GitHub compare API returned ${response.status}`);
    const { status } = (await response.json()) as { status?: unknown };
    return status === "ahead" || status === "identical";
  };
