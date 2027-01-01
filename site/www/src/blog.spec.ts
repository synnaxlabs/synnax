// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import fs from "node:fs";
import path from "node:path";

import type { APIContext } from "astro";
import matter from "gray-matter";
import { describe, expect, it, vi } from "vitest";

import { GET as rss } from "@/pages/blog/rss.xml";
import { GET as llms } from "@/pages/llms.txt";
import { GET as sitemap } from "@/pages/sitemap.xml";

import config from "../astro.config";

const WWW = "https://www.synnaxlabs.com";
const DOCS = "https://docs.synnaxlabs.com";
const DIR = path.join(import.meta.dirname, "blog");
const SLUGS = fs.readdirSync(DIR);

// Astro fills the collection only in a build, so the specs read the posts themselves.
vi.mock("astro:content", () => {
  const dir = path.join(import.meta.dirname, "blog");
  const posts = fs.readdirSync(dir).map((id) => {
    const { data } = matter.read(path.join(dir, id, "index.mdx"));
    return { id, data: { ...data, published: new Date(data.published) } };
  });
  return { getCollection: async () => posts };
});

// The posts that shipped on the docs site, which feed readers know by their URL there.
const MOVED = [
  "history-of-the-hmi",
  "introducing-arc",
  "introducing-synnax-desktop",
  "labjack-data-acquisition",
  "one-billion-rows",
  "rigetti",
];

const get = async (
  route: (context: APIContext) => Response | Promise<Response>,
): Promise<string> =>
  await (await route({ site: new URL(config.site!) } as APIContext)).text();

const all = (text: string, pattern: RegExp): string[] =>
  [...text.matchAll(pattern)].map((match) => match[1]);

describe("blog", () => {
  it("should list every post in the sitemap", async () => {
    const locs = all(await get(sitemap), /<loc>([^<]+)<\/loc>/g);
    expect(locs).toContain(`${WWW}/blog`);
    for (const slug of SLUGS) expect(locs).toContain(`${WWW}/blog/${slug}`);
  });

  it("should list the Markdown copy of every post in llms.txt", async () => {
    const text = await get(llms);
    for (const slug of SLUGS) expect(text).toContain(`(${WWW}/blog/${slug}.md)`);
  });

  describe("feed", () => {
    it("should link every post on the website, newest first", async () => {
      const xml = await get(rss);
      const links = all(xml, /<item>[^]*?<link>([^<]+)<\/link>/g);
      expect([...links].sort()).toEqual(
        SLUGS.map((slug) => `${WWW}/blog/${slug}`).sort(),
      );
      const dates = all(xml, /<pubDate>([^<]+)<\/pubDate>/g).map((d) => Date.parse(d));
      expect(dates).toEqual([...dates].sort((a, b) => b - a));
      expect(xml).toContain(`<atom:link href="${WWW}/blog/rss.xml" rel="self"`);
    });

    it("should keep the ids that posts had on the docs site", async () => {
      const ids = all(await get(rss), /<guid>([^<]+)<\/guid>/g);
      for (const slug of MOVED) expect(ids).toContain(`${DOCS}/blog/${slug}`);
      expect(new Set(ids).size).toBe(SLUGS.length);
    });
  });

  it.each(SLUGS)("should link %s to no docs page by a relative path", (slug) => {
    const source = fs.readFileSync(path.join(DIR, slug, "index.mdx"), "utf8");
    const links = all(source, /(?:\]\(|href=")(\/[^)"\s]*)/g);
    for (const link of links) expect(link).toMatch(/^\/(blog\/|contact#|#)/);
  });

  // A raw image skips the image service, so it ships at its full size.
  it.each(SLUGS)("should size every picture of %s", (slug) => {
    const source = fs.readFileSync(path.join(DIR, slug, "index.mdx"), "utf8");
    expect(source).not.toMatch(/<img\b|!\[[^\]]*\]\(/);
  });
});
