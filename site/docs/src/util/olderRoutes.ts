// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Version } from "@/util/version";

const TIMEOUT_MS = 5_000;

const LOCATION = /<loc>(.*?)<\/loc>/g;

// The trigger of the version menu, which names the release that a site describes. The
// sites of frozen trains have it too, and they get no new build.
const TRIGGER = /version-menu__trigger[^>]*>\s*<span[^>]*>\s*v(\d+\.\d+)\./;

/** Returns the train that a docs page describes, or null when it names none. */
export const trainOf = (html: string): string | null => TRIGGER.exec(html)?.[1] ?? null;

export interface Options {
  fetch?: typeof globalThis.fetch;
  warn?: (message: string) => void;
}

/**
 * Lists the routes of each listed version older than the given one, by the origin of
 * its site, from the site's sitemap. A site that does not answer, or that does not
 * serve its version yet, gives a warning and no entry, so it never fails a build.
 */
export const fetchOlderRoutes = async (
  { name, versions }: Pick<Version, "name" | "versions">,
  { fetch = globalThis.fetch, warn = console.warn }: Options = {},
): Promise<Record<string, string[]>> => {
  // The versions go from newest to oldest. A newer site redirects the routes it moved,
  // which its sitemap does not list, so only an older one can lack a page for good.
  const older = versions.slice(versions.findIndex((v) => v.name === name) + 1);
  const list = async (train: string, url: string): Promise<[string, string[]][]> => {
    const signal = AbortSignal.timeout(TIMEOUT_MS);
    const read = async (path: string): Promise<string> => {
      const response = await fetch(`${url}${path}`, { signal });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      return await response.text();
    };
    try {
      // A release deploys every version at once, so the root can still serve the train
      // before. The page comes first: if the site changes between the two reads, the
      // page is the old one, and the check fails.
      const served = trainOf(await read("/reference"));
      if (served !== train) throw new Error(`it serves ${served}, not ${train}`);
      const locations = [...(await read("/sitemap.xml")).matchAll(LOCATION)];
      if (locations.length === 0) throw new Error("the sitemap is empty");
      return [[url, locations.map(([, location]) => new URL(location).pathname)]];
    } catch (error) {
      warn(`The version menu cannot tell which pages ${url} lacks: ${String(error)}`);
      return [];
    }
  };
  return Object.fromEntries(
    (await Promise.all(older.map(async (v) => await list(v.name, v.url)))).flat(),
  );
};
