// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// This file imports no packages, so the deploy job can run it with Node alone.

const VERCEL_URL = "https://api.vercel.com";

/** A production deployment of the docs project. */
export interface Deployment {
  id: string;
  /** When Vercel created it, in milliseconds since the Unix epoch. */
  created: number;
}

export interface Vercel {
  /** Returns every production deployment of the project. */
  deployments: () => Promise<Deployment[]>;
  /** Returns the IDs of the deployments that the project's domains serve. */
  served: () => Promise<Set<string>>;
  remove: (id: string) => Promise<void>;
}

export interface PruneOptions {
  /** The current time, in milliseconds since the Unix epoch. */
  now: number;
  /** How long to keep a deployment that no domain serves, in milliseconds. */
  keep: number;
  /** The most deployments to remove in one run. */
  limit: number;
}

/**
 * Removes the production deployments that no domain serves and that are older than
 * `keep`, oldest first, and returns their IDs. Each docs version serves from its own
 * domain, so a Vercel retention policy for production could remove an old version's
 * site. A deploy in progress serves no domain yet, so `keep` must be longer than a
 * deploy takes.
 */
export const prune = async (
  vercel: Vercel,
  { now, keep, limit }: PruneOptions,
): Promise<string[]> => {
  const served = await vercel.served();
  const stale = (await vercel.deployments())
    .filter(({ id, created }) => !served.has(id) && now - created > keep)
    .sort((a, b) => a.created - b.created)
    .slice(0, limit)
    .map(({ id }) => id);
  for (const id of stale) await vercel.remove(id);
  return stale;
};

export interface VercelOptions {
  /** A Vercel token that can read and delete the project's deployments. */
  token: string;
  /** The Vercel team that owns the project. */
  team: string;
  project: string;
  fetch?: typeof fetch;
}

interface Page {
  pagination?: { next?: number | null } | null;
}

/** Creates a Vercel client that reads and removes the project's deployments. */
export const createVercel = ({
  token,
  team,
  project,
  fetch: fetcher = globalThis.fetch,
}: VercelOptions): Vercel => {
  const request = async (path: string, method = "GET"): Promise<Response> => {
    const separator = path.includes("?") ? "&" : "?";
    const response = await fetcher(`${VERCEL_URL}${path}${separator}teamId=${team}`, {
      method,
      headers: { Authorization: `Bearer ${token}` },
    });
    if (!response.ok)
      throw new Error(`Vercel returned ${response.status} for ${method} ${path}`);
    return response;
  };
  // Reads every page of a list, newest first.
  const list = async <T>(path: string, items: (page: unknown) => T[]): Promise<T[]> => {
    const all: T[] = [];
    let until: number | null | undefined;
    do {
      const cursor = until == null ? "" : `&until=${until}`;
      const page = (await (await request(`${path}&limit=100${cursor}`)).json()) as Page;
      all.push(...items(page));
      until = page.pagination?.next;
    } while (until != null);
    return all;
  };
  return {
    deployments: async () =>
      await list(`/v6/deployments?projectId=${project}&target=production`, (page) =>
        (
          (page as { deployments?: { uid: string; created: number }[] }).deployments ??
          []
        ).map(({ uid, created }) => ({ id: uid, created })),
      ),
    served: async () => {
      const domains = (await (
        await request(`/v9/projects/${project}/domains?limit=100`)
      ).json()) as { domains?: { name: string }[] };
      const names = (domains.domains ?? []).map(({ name }) => name);
      if (names.length === 0) throw new Error(`Project ${project} has no domains`);
      const served = new Set<string>();
      for (const name of names) {
        const alias = (await (await request(`/v4/aliases/${name}`)).json()) as {
          deploymentId?: string | null;
        };
        if (alias.deploymentId == null || alias.deploymentId === "")
          throw new Error(`${name} serves no deployment`);
        served.add(alias.deploymentId);
      }
      return served;
    },
    remove: async (id) => {
      await request(`/v13/deployments/${id}`, "DELETE");
    },
  };
};
