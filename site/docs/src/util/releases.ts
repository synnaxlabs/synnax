// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { breaker, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

export type Product = "console" | "core" | "driver" | "desktop";
const PRODUCTS: readonly Product[] = ["console", "core", "driver", "desktop"];
const isProduct = (name: string): name is Product =>
  PRODUCTS.some((product) => product === name);
export type Channel = "stable" | "next";

const REPO = "synnaxlabs/synnax";
const API_URL = `https://api.github.com/repos/${REPO}/releases?per_page=100`;
const MAX_PAGES = 20;
const NEXT_LINK = /<([^>]+)>;\s*rel="next"/;
const TAG = /^(console|core|driver|desktop)\/v(\d+)\.(\d+)\.(\d+)(?:-rc\.(\d+))?$/;

/** Builds the tag a product release carries, such as `console/v0.59.0`. */
export const tag = (product: Product, version: string): string =>
  `${product}/v${version}`;

/** Returns the train of a version, such as `0.61` for `0.61.4`. */
export const train = (version: string): string =>
  version.split(".").slice(0, 2).join(".");

/** Builds the download URL of an asset on a product release. */
export const assetURL = (product: Product, version: string, asset: string): string =>
  `https://github.com/${REPO}/releases/download/${tag(product, version)}/${asset}`;

/**
 * Converts a release version to the version in an app's installer names. The MSI
 * bundler accepts only a numeric pre-release, so candidate `1.0.0-rc.1` builds as
 * `1.0.0-1`.
 */
export const appVersion = (version: string): string => version.replace("-rc.", "-");

/** Builds the URL of the updater manifest on a release of an app. */
export const manifestURL = (product: Product, version: string): string =>
  assetURL(product, version, "latest.json");

interface Parsed {
  product: Product;
  version: string;
  order: number[];
  candidate: boolean;
}

const parse = (tagName: string): Parsed | null => {
  const match = TAG.exec(tagName);
  if (match == null) return null;
  const [, product, major, minor, patch, rc] = match;
  if (!isProduct(product)) return null;
  const candidate = rc != null;
  // A stable release outranks every candidate for its version.
  const rank = candidate ? Number(rc) : Infinity;
  return {
    product,
    version: tagName.slice(product.length + 2),
    order: [Number(major), Number(minor), Number(patch), rank],
    candidate,
  };
};

const compare = (a: number[], b: number[]): number => {
  for (let i = 0; i < a.length; i++) if (a[i] !== b[i]) return a[i] - b[i];
  return 0;
};

/** A release as the GitHub API lists it, reduced to the fields the lookup reads. */
const releaseZ = z.object({
  tag_name: z.string(),
  draft: z.boolean(),
  prerelease: z.boolean(),
  /** An ISO 8601 time, or null on a draft. */
  published_at: z.string().nullable(),
  assets: z.array(z.object({ name: z.string() })),
});
const listingZ = z.array(releaseZ);

export type Release = z.infer<typeof releaseZ>;

const trainOf = ({ order: [major, minor] }: Parsed): string => `${major}.${minor}`;

const published = function* (
  releases: Release[],
  product: Product,
  channel: Channel,
): Generator<Parsed> {
  for (const release of releases) {
    if (release.draft) continue;
    const parsed = parse(release.tag_name);
    if (parsed == null || parsed.product !== product) continue;
    if (channel === "stable" && (parsed.candidate || release.prerelease)) continue;
    yield parsed;
  }
};

/**
 * Finds the highest version among the listed releases of a product. Semver order,
 * never release date, so a hotfix on an old train never outranks the current one.
 * @param channel - `stable` skips candidates; `next` ranks candidates with stables.
 * @param train - Keeps to one train, such as `0.61`.
 * @returns The version without the tag prefix, such as `0.59.0`, or null if the
 * product has no published release on the channel.
 */
export const highest = (
  releases: Release[],
  product: Product,
  channel: Channel,
  train?: string,
): string | null => {
  let best: Parsed | null = null;
  for (const parsed of published(releases, product, channel)) {
    if (train != null && trainOf(parsed) !== train) continue;
    if (best == null || compare(parsed.order, best.order) > 0) best = parsed;
  }
  return best?.version ?? null;
};

const trains = (releases: Release[], product: Product): string[] => {
  const orders = new Map<string, number[]>();
  for (const parsed of published(releases, product, "stable"))
    orders.set(trainOf(parsed), parsed.order);
  return [...orders].sort(([, a], [, b]) => compare(b, a)).map(([train]) => train);
};

export interface Options {
  /**
   * Resolves to a GitHub token that raises the API rate limit. Unauthenticated lookups
   * still work.
   */
  token?: () => Promise<string>;
  /** How long one listing serves lookups. Defaults to five minutes. */
  ttl?: TimeSpan;
  /** The train the docs describe, such as `0.61`. `documented` keeps to it. */
  train?: string;
  /**
   * Paces the retries of a page that fails with a 5xx status. Defaults to three retries
   * over seven seconds.
   */
  retry?: breaker.Config;
  fetch?: typeof fetch;
  now?: () => number;
}

const DEFAULT_RETRY: breaker.Config = {
  baseInterval: TimeSpan.seconds(1),
  maxRetries: 3,
  scale: 2,
};

interface Listing {
  releases: Promise<Release[]>;
  expires: number;
}

/** Looks up the latest product versions from GitHub releases, caching the listing. */
export class Releases {
  private readonly token?: () => Promise<string>;
  private readonly ttl: number;
  private readonly train?: string;
  private readonly retry: breaker.Config;
  private readonly fetcher: typeof fetch;
  private readonly now: () => number;
  private listing: Listing | null = null;

  constructor({
    token,
    ttl = TimeSpan.minutes(5),
    train,
    retry = DEFAULT_RETRY,
    fetch: fetcher = globalThis.fetch,
    now = Date.now,
  }: Options = {}) {
    this.token = token;
    this.ttl = ttl.milliseconds;
    this.train = train;
    this.retry = retry;
    this.fetcher = fetcher;
    this.now = now;
  }

  /**
   * Returns the highest published version of a product.
   * @param channel - `stable` (default) or `next`, which includes candidates.
   * @throws {Error} if the API is unreachable or lists no such release.
   */
  async latest(product: Product, channel: Channel = "stable"): Promise<string> {
    const version = highest(await this.list(), product, channel);
    if (version == null)
      throw new Error(`GitHub lists no ${channel} ${product} release`);
    return version;
  }

  /**
   * Returns the newest stable release of a product that the docs describe. Desktop has
   * its own version line, so it takes the newest stable release.
   * @throws {Error} if the API is unreachable or lists no such release.
   */
  async documented(product: Product): Promise<string> {
    if (product === "desktop" || this.train == null) return await this.latest(product);
    return await this.onTrain(product, this.train);
  }

  /**
   * Returns the newest stable release of a product on the train before the documented
   * one, such as `0.61.4` when the docs describe `0.62`.
   * @throws {Error} if the API is unreachable or lists no earlier train.
   */
  async previous(product: Product): Promise<string> {
    const current = train(await this.documented(product));
    const listed = await this.trains(product);
    const index = listed.indexOf(current);
    const earlier = index < 0 ? undefined : listed[index + 1];
    if (earlier == null)
      throw new Error(`GitHub lists no stable ${product} release before ${current}`);
    return await this.onTrain(product, earlier);
  }

  /**
   * Returns the newest release of a product on a train, such as `0.60`.
   * @param channel - `stable` (default) or `next`, which includes candidates.
   * @throws {Error} if the API is unreachable or lists no such release.
   */
  async onTrain(
    product: Product,
    train: string,
    channel: Channel = "stable",
  ): Promise<string> {
    const version = highest(await this.list(), product, channel, train);
    if (version == null)
      throw new Error(
        `GitHub lists no ${channel} ${product} release on train ${train}`,
      );
    return version;
  }

  /**
   * Lists the trains with a stable release of a product, newest first.
   * @throws {Error} if the API is unreachable.
   */
  async trains(product: Product): Promise<string[]> {
    return trains(await this.list(), product);
  }

  /**
   * Returns when the stable release of a product version was published, or null if the
   * version has no stable release.
   * @param version - The version without the tag prefix, such as `0.59.0`.
   * @throws {Error} if the API is unreachable.
   */
  async publishedAt(product: Product, version: string): Promise<Date | null> {
    const name = tag(product, version);
    if (parse(name)?.candidate !== false) return null;
    const release = (await this.list()).find(
      ({ tag_name, draft, prerelease }) => tag_name === name && !draft && !prerelease,
    );
    return release?.published_at == null ? null : new Date(release.published_at);
  }

  /**
   * Checks if a release of a product has an asset, such as an installer that only later
   * releases have.
   * @param version - The version without the tag prefix, such as `0.59.0`.
   * @throws {Error} if the API is unreachable.
   */
  async has(product: Product, version: string, asset: string): Promise<boolean> {
    const name = tag(product, version);
    return (await this.list()).some(
      ({ tag_name, assets }) =>
        tag_name === name && assets.some((file) => file.name === asset),
    );
  }

  private list(): Promise<Release[]> {
    const now = this.now();
    if (this.listing != null && this.listing.expires > now)
      return this.listing.releases;
    const releases = this.fetchListing();
    const listing = { releases, expires: now + this.ttl };
    this.listing = listing;
    // A failed listing is not cached, so the next lookup retries.
    void releases.catch(() => {
      if (this.listing === listing) this.listing = null;
    });
    return releases;
  }

  // GitHub lists by creation date, and every product release is newer than every
  // legacy one, so the walk stops at the first page without a product release.
  private async fetchListing(): Promise<Release[]> {
    const headers: Record<string, string> = { Accept: "application/vnd.github+json" };
    if (this.token != null) headers.Authorization = `Bearer ${await this.token()}`;
    const releases: Release[] = [];
    let url: string | null = API_URL;
    for (let page = 0; url != null && page < MAX_PAGES; page++) {
      const retries = new breaker.Breaker(this.retry);
      let response: Response = await this.fetcher(url, { headers });
      while (response.status >= 500 && (await retries.wait()))
        response = await this.fetcher(url, { headers });
      if (!response.ok)
        throw new Error(`GitHub releases API returned ${response.status}`);
      const listed = listingZ.safeParse(await response.json());
      if (!listed.success) throw new Error("GitHub releases API returned no list");
      releases.push(...listed.data);
      if (!listed.data.some(({ tag_name }) => parse(tag_name) != null)) break;
      url = NEXT_LINK.exec(response.headers.get("link") ?? "")?.[1] ?? null;
    }
    return releases;
  }
}
