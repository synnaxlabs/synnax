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
 * to its own host, so the ref that builds that train must hold the commit. A train with
 * no ref, such as a frozen one, keeps its own site.
 */
export const check = async (
  { version, ref, commit, host, refs }: Target,
  { served: read, holds }: Lookups,
): Promise<string | null> => {
  const served = await read(host);
  if (served == null) return null;
  if (served.version === version) {
    if (await holds(commit, served.commit)) return null;
    return `${version} at ${ref} lacks ${served.commit}, which ${host} serves now`;
  }
  const moved = refs[served.version];
  if (moved == null || (await holds(moved, served.commit))) return null;
  return (
    `${served.version} at ${moved} lacks ${served.commit}, which ${host} serves now, ` +
    `and ${version} moves ${served.version} to its own host`
  );
};

/**
 * Creates a holds lookup that reads the GitHub compare API. A token raises the rate
 * limit.
 */
export const createHolds =
  (token?: string): Lookups["holds"] =>
  async (ref, base) => {
    const headers: Record<string, string> = { Accept: "application/vnd.github+json" };
    if (token != null && token !== "") headers.Authorization = `Bearer ${token}`;
    const url = `${COMPARE_URL}/${base}...${ref}?per_page=1`;
    const response = await fetch(url, { headers });
    // The compare API answers 404 when a ref does not exist.
    if (response.status === 404) return false;
    if (!response.ok) throw new Error(`GitHub compare API returned ${response.status}`);
    const { status } = (await response.json()) as { status?: unknown };
    return status === "ahead" || status === "identical";
  };
