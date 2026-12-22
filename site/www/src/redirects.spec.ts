// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { describe, expect, it } from "vitest";

import vercel from "../vercel.json";

const PAGES = new Set(
  Object.keys(import.meta.glob("/src/pages/**/*.astro")).map(
    (file) => file.replace(/^\/src\/pages/, "").replace(/(index)?\.astro$/, "") || "/",
  ),
);

const { redirects } = vercel;

describe("redirects", () => {
  it("should not hide a page of the site", () => {
    for (const { source } of redirects)
      expect(PAGES, source).not.toContain(source.replace("/:path*", ""));
  });

  it("should send each path straight to a page that exists", () => {
    for (const { source, destination } of redirects) {
      const url = new URL(destination, "https://www.synnaxlabs.com");
      if (url.hostname === "www.synnaxlabs.com")
        expect(PAGES, source).toContain(url.pathname);
      else expect(url.hostname, source).toBe("docs.synnaxlabs.com");
    }
  });

  it("should redirect each path once", () => {
    const sources = redirects.map(({ source }) => source);
    expect(new Set(sources).size).toBe(sources.length);
  });

  it("should keep a path temporary while it could still get a page of its own", () => {
    const temporary = redirects.filter((r) => !r.permanent).map((r) => r.source);
    expect(temporary).toEqual(
      expect.arrayContaining([
        "/pricing",
        "/security",
        "/careers/:path*",
        "/customers",
      ]),
    );
  });
});
