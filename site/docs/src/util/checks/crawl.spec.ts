// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import fs from "fs";
import { describe, expect, it } from "vitest";

import {
  docFiles,
  enumerateRoutes,
  locate,
  locateSource,
  postRefs,
} from "@/util/checks/crawl";

const DOCS_HOST = "docs.synnaxlabs.com";

describe("crawl", () => {
  describe("docFiles", () => {
    it("should list the docs pages relative to src/docs", () => {
      expect(docFiles()).toEqual(
        expect.arrayContaining(["reference/channels/create.mdx"]),
      );
    });

    it("should only list routed MDX files", () => {
      for (const f of docFiles()) {
        expect(f).toMatch(/\.mdx$/);
        expect(f).not.toMatch(/(^|\/)_/);
      }
    });
  });

  describe("locateSource", () => {
    const ROUTE = "/reference/channels/create";
    const NEEDLE = "<Client.Tabs";

    it("should point at the n-th match after skipping the ones before it", () => {
      const first = locateSource(ROUTE, NEEDLE);
      const second = locateSource(ROUTE, NEEDLE, 1);
      if (first == null || second == null) throw new Error("no Client.Tabs found");
      expect(second.line).toBeGreaterThan(first.line);
      const lines = fs.readFileSync(second.file, "utf8").split("\n");
      expect(lines[first.line - 1]).toContain(NEEDLE);
      expect(lines[second.line - 1]).toContain(NEEDLE);
    });

    it("should return null when it skips every match", () => {
      expect(locateSource(ROUTE, NEEDLE, 1000)).toBeNull();
      expect(locate(ROUTE, NEEDLE, 1000)).toBe(ROUTE);
    });
  });

  describe("enumerateRoutes", () => {
    it("should hold the routes of docs pages and Astro pages", () => {
      expect(enumerateRoutes()).toEqual(
        expect.arrayContaining(["/reference/channels/create", "/privacy-policy"]),
      );
    });

    it("should leave out dynamic routes, partials, and endpoints", () => {
      const routes = enumerateRoutes();
      expect(routes.filter((r) => r.includes("["))).toEqual([]);
      expect(routes.filter((r) => /(^|\/)_/.test(r))).toEqual([]);
      expect(routes).not.toContain("/llms.txt");
      expect(routes).not.toContain("/sitemap.xml");
    });

    it("should hold each route once", () => {
      const routes = enumerateRoutes();
      expect(new Set(routes).size).toBe(routes.length);
    });
  });

  describe("postRefs", () => {
    it("should find every docs link of the blog posts at its line", () => {
      const refs = postRefs().filter(({ href }) => new URL(href).host === DOCS_HOST);
      expect(refs.length).toBeGreaterThan(0);
      for (const { at, href } of refs) {
        if (at == null) throw new Error(`no source for ${href}`);
        const lines = fs.readFileSync(at.file, "utf8").split("\n");
        expect(lines[at.line - 1]).toContain(href);
      }
      const files = new Set(refs.map(({ at }) => at!.file));
      // The `guid` of a moved post is its old URL, which is an id and not a link.
      const mentions = [...files].flatMap((file) =>
        fs
          .readFileSync(file, "utf8")
          .replace(/^guid: .*$/m, "")
          .split(`https://${DOCS_HOST}`)
          .slice(1),
      );
      expect(refs).toHaveLength(mentions.length);
    });
  });
});
