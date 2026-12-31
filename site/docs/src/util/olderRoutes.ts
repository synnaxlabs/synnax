// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Version } from "@/util/version";

const TIMEOUT_MS = 10_000;

const LOCATION = /<loc>(.*?)<\/loc>/g;

export interface Options {
  fetch?: typeof globalThis.fetch;
  warn?: (message: string) => void;
}

/**
 * Lists the routes of each listed version older than the given one, by the origin of
 * its site, from the site's sitemap. A site that does not answer gives a warning and
 * no entry, so it never fails a build.
 */
export const fetchOlderRoutes = async (
  { name, versions }: Pick<Version, "name" | "versions">,
  { fetch = globalThis.fetch, warn = console.warn }: Options = {},
): Promise<Record<string, string[]>> => {
  // The versions go from newest to oldest. A newer site redirects the routes it moved,
  // which its sitemap does not list, so only an older one can lack a page for good.
  const older = versions.slice(versions.findIndex((v) => v.name === name) + 1);
  const list = async (url: string): Promise<[string, string[]][]> => {
    try {
      const response = await fetch(`${url}/sitemap.xml`, {
        signal: AbortSignal.timeout(TIMEOUT_MS),
      });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const locations = [...(await response.text()).matchAll(LOCATION)];
      if (locations.length === 0) throw new Error("the sitemap is empty");
      return [[url, locations.map(([, location]) => new URL(location).pathname)]];
    } catch (error) {
      warn(`The version menu cannot tell which pages ${url} lacks: ${String(error)}`);
      return [];
    }
  };
  return Object.fromEntries(
    (await Promise.all(older.map(async ({ url }) => await list(url)))).flat(),
  );
};
