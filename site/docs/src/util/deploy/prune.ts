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

/** How many deployments prune removes before it reads what the domains serve again. */
export const RECHECK_EVERY = 10;

/** A production deployment of the docs project. */
export interface Deployment {
  id: string;
  /** When Vercel created it, in milliseconds since the Unix epoch. */
  created: number;
  /** The docs version it builds, or null for a deployment that records none. */
  version: string | null;
}

/** The longest that the client waits for Vercel's rate limit to reset. */
export const MAX_WAIT = 60 * 1000;

/** How many times the client waits for Vercel's rate limit before it gives up. */
export const MAX_WAITS = 3;

/**
 * Vercel's rate limit stopped a request, and the limit resets later than `MAX_WAIT`
 * from now, or the request waited `MAX_WAITS` times.
 */
export class RateLimitError extends Error {
  constructor(method: string, path: string) {
    super(`Vercel returned 429 for ${method} ${path}`);
    this.name = "RateLimitError";
  }
}

export interface Vercel {
  /** Returns every ready production deployment of the project. */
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
 * site. It keeps the newest deployment of each version that no domain serves, so a
 * host can roll back. A deploy in progress serves no domain yet, so `keep` must be
 * longer than a deploy takes. It reads what the domains serve again every
 * `RECHECK_EVERY` removals, so a rollback during a run does not lose its deployment.
 * When Vercel's rate limit stops a removal, it stops and leaves the rest to the next
 * run.
 */
export const prune = async (
  vercel: Vercel,
  { now, keep, limit }: PruneOptions,
): Promise<string[]> => {
  const deployments = await vercel.deployments();
  let served = await vercel.served();
  const newest = new Map<string | null, Deployment>();
  for (const deployment of deployments) {
    if (served.has(deployment.id)) continue;
    const kept = newest.get(deployment.version);
    if (kept == null || deployment.created > kept.created)
      newest.set(deployment.version, deployment);
  }
  const rollbacks = new Set([...newest.values()].map(({ id }) => id));
  const stale = deployments
    .filter(
      ({ id, created }) =>
        !served.has(id) && !rollbacks.has(id) && now - created > keep,
    )
    .sort((a, b) => a.created - b.created)
    .slice(0, limit);
  const removed: string[] = [];
  for (const [i, { id }] of stale.entries()) {
    if (i > 0 && i % RECHECK_EVERY === 0) served = await vercel.served();
    if (served.has(id)) continue;
    try {
      await vercel.remove(id);
    } catch (e) {
      if (e instanceof RateLimitError) break;
      throw e as Error;
    }
    removed.push(id);
  }
  return removed;
};

export interface VercelOptions {
  /** A Vercel token that can read and delete the project's deployments. */
  token: string;
  /** The Vercel team that owns the project. */
  team: string;
  project: string;
  fetch?: typeof fetch;
  /** Returns the current time, in milliseconds since the Unix epoch. */
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
}

interface Page {
  pagination?: { next?: number | null } | null;
}

interface DeploymentPage {
  deployments?: {
    uid: string;
    created: number;
    meta?: { docsVersion?: unknown } | null;
  }[];
}

/** Creates a Vercel client that reads and removes the project's deployments. */
export const createVercel = ({
  token,
  team,
  project,
  fetch: fetcher = globalThis.fetch,
  now = Date.now,
  sleep = async (ms) => await new Promise((resolve) => setTimeout(resolve, ms)),
}: VercelOptions): Vercel => {
  const call = async (path: string, method = "GET"): Promise<Response> => {
    const separator = path.includes("?") ? "&" : "?";
    return await fetcher(`${VERCEL_URL}${path}${separator}teamId=${team}`, {
      method,
      headers: { Authorization: `Bearer ${token}` },
    });
  };
  // Returns how long to wait before Vercel's rate limit lets a request through.
  const wait = (response: Response): number => {
    const retryAfter = Number(response.headers.get("Retry-After"));
    if (retryAfter > 0) return retryAfter * 1000;
    const reset = Number(response.headers.get("X-RateLimit-Reset"));
    if (reset > 0) return reset * 1000 - now();
    return Infinity;
  };
  const request = async (path: string, method = "GET"): Promise<Response> => {
    let response = await call(path, method);
    for (let waits = 0; response.status === 429; waits++) {
      const ms = wait(response);
      if (waits === MAX_WAITS || !(ms <= MAX_WAIT))
        throw new RateLimitError(method, path);
      await sleep(Math.max(ms, 0));
      response = await call(path, method);
    }
    if (!response.ok)
      throw new Error(`Vercel returned ${response.status} for ${method} ${path}`);
    return response;
  };
  // Reads every page of a list, newest first.
  const list = async <T>(path: string, items: (page: unknown) => T[]): Promise<T[]> => {
    const all: T[] = [];
    const separator = path.includes("?") ? "&" : "?";
    let until: number | null | undefined;
    do {
      const cursor = until == null ? "" : `&until=${until}`;
      const response = await request(`${path}${separator}limit=100${cursor}`);
      const page = (await response.json()) as Page;
      all.push(...items(page));
      until = page.pagination?.next;
    } while (until != null);
    return all;
  };
  return {
    deployments: async () =>
      await list(
        `/v6/deployments?projectId=${project}&target=production&state=READY`,
        (page) =>
          ((page as DeploymentPage).deployments ?? []).map(
            ({ uid, created, meta }) => ({
              id: uid,
              created,
              version:
                typeof meta?.docsVersion === "string" && meta.docsVersion !== ""
                  ? meta.docsVersion
                  : null,
            }),
          ),
      ),
    served: async () => {
      const names = await list(`/v9/projects/${project}/domains`, (page) =>
        ((page as { domains?: { name: string }[] }).domains ?? []).map(
          ({ name }) => name,
        ),
      );
      if (names.length === 0) throw new Error(`Project ${project} has no domains`);
      const served = new Set<string>();
      for (const name of names) {
        const response = await call(`/v4/aliases/${name}`);
        // The alias API answers 404 when a host that a deploy just added serves
        // nothing yet. Such a host protects no deployment, so prune skips it.
        if (response.status === 404) continue;
        if (!response.ok)
          throw new Error(
            `Vercel returned ${response.status} for GET /v4/aliases/${name}`,
          );
        const { deploymentId } = (await response.json()) as {
          deploymentId?: string | null;
        };
        if (deploymentId != null && deploymentId !== "") served.add(deploymentId);
      }
      return served;
    },
    remove: async (id) => {
      await request(`/v13/deployments/${id}`, "DELETE");
    },
  };
};
