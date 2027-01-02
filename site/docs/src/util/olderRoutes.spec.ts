// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it, vi } from "vitest";

import { fetchOlderRoutes, trainOf } from "@/util/olderRoutes";
import { NEXT, resolve, ROOT } from "@/util/version";

const OLD = "https://v0-61.docs.synnaxlabs.com";

const TRAINS = ["0.62", "0.61"];

// Every version's sitemap names the root as its host.
const sitemap = (...routes: string[]): Response =>
  new Response(routes.map((route) => `<url><loc>${ROOT}${route}</loc></url>`).join(""));

const page = (release: string): Response =>
  new Response(
    `<summary class="version-menu__trigger"><span>${release}</span></summary>`,
  );

const run = async (name: string, sites: Record<string, () => Response>) => {
  const warn = vi.fn();
  const fetch = async (url: string): Promise<Response> => sites[url]();
  const routes = await fetchOlderRoutes(resolve(name, TRAINS, null), {
    fetch: fetch as typeof globalThis.fetch,
    warn,
  });
  return { routes, warn };
};

describe("fetchOlderRoutes", () => {
  it("should list the routes of every older version", async () => {
    const { routes, warn } = await run(NEXT, {
      [`${ROOT}/reference`]: () => page("v0.62.2"),
      [`${ROOT}/sitemap.xml`]: () => sitemap("/reference", "/reference/ranges/sift"),
      [`${OLD}/reference`]: () => page("v0.61.4"),
      [`${OLD}/sitemap.xml`]: () => sitemap("/reference"),
    });
    expect(routes).toEqual({
      [ROOT]: ["/reference", "/reference/ranges/sift"],
      [OLD]: ["/reference"],
    });
    expect(warn).not.toHaveBeenCalled();
  });

  it("should not ask a newer version", async () => {
    const { routes } = await run("0.62", {
      [`${OLD}/reference`]: () => page("v0.61.4"),
      [`${OLD}/sitemap.xml`]: () => sitemap("/reference"),
    });
    expect(Object.keys(routes)).toEqual([OLD]);
  });

  it.each<[string, () => Response]>([
    [
      "cannot be reached",
      () => {
        throw new Error("offline");
      },
    ],
    ["answers with an error", () => new Response("", { status: 500 })],
    ["has an empty sitemap", () => sitemap()],
  ])("should warn and leave out a site that %s", async (_, answer) => {
    const { routes, warn } = await run(NEXT, {
      [`${ROOT}/reference`]: () => page("v0.62.2"),
      [`${ROOT}/sitemap.xml`]: () => sitemap("/reference"),
      [`${OLD}/reference`]: () => page("v0.61.4"),
      [`${OLD}/sitemap.xml`]: answer,
    });
    expect(routes).toEqual({ [ROOT]: ["/reference"] });
    expect(warn).toHaveBeenCalledExactlyOnceWith(expect.stringContaining(OLD));
  });

  // During the release of 0.62, the root still serves 0.61, whose own host is new.
  it("should use no pages of a root that still serves the train before", async () => {
    const { routes, warn } = await run(NEXT, {
      [`${ROOT}/reference`]: () => page("v0.61.4"),
      [`${ROOT}/sitemap.xml`]: () => sitemap("/reference"),
      [`${OLD}/reference`]: () => {
        throw new Error("no such host");
      },
    });
    expect(routes).toEqual({});
    expect(warn).toHaveBeenCalledWith(expect.stringContaining("serves 0.61, not 0.62"));
    expect(warn).toHaveBeenCalledWith(expect.stringContaining(OLD));
  });

  it("should use no pages of a site that does not name its version", async () => {
    const { routes, warn } = await run("0.62", {
      [`${OLD}/reference`]: () => new Response("<html></html>"),
      [`${OLD}/sitemap.xml`]: () => sitemap("/reference"),
    });
    expect(routes).toEqual({});
    expect(warn).toHaveBeenCalledOnce();
  });
});

describe("trainOf", () => {
  it("should read the train of a release", () => {
    expect(trainOf('<b class="version-menu__trigger"><span>v0.62.2</span>')).toBe(
      "0.62",
    );
  });

  it("should give no train for the next docs", () => {
    expect(trainOf('<b class="version-menu__trigger"><span>Next</span>')).toBeNull();
  });
});
