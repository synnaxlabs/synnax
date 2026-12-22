// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import vercel from "../../vercel.json";

const WWW = "https://www.synnaxlabs.com";

/** The first redirect that Vercel applies to a path, as the sources below write it. */
const redirect = (source: string) =>
  vercel.redirects.find((entry) => entry.source === source);

describe("vercel.json redirects", () => {
  it("should send the blog, its posts, and its feed to the website for good", () => {
    expect(redirect("/blog/:path*")).toEqual({
      source: "/blog/:path*",
      destination: `${WWW}/blog/:path*`,
      permanent: true,
    });
  });

  it("should send the old benchmark guide to its post in one hop", () => {
    expect(redirect("/guides/comparison/performance/one-billion-rows")).toEqual({
      source: "/guides/comparison/performance/one-billion-rows",
      destination: `${WWW}/blog/one-billion-rows`,
      permanent: true,
    });
  });

  it("should match the benchmark guide before the redirect of all guides", () => {
    const sources = vercel.redirects.map(({ source }) => source);
    expect(
      sources.indexOf("/guides/comparison/performance/one-billion-rows"),
    ).toBeLessThan(sources.indexOf("/guides/:slug*"));
  });
});
