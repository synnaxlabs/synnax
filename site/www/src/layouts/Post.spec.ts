// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { fromPage } from "@synnaxlabs/site-common/util/markdown";
import type { ComponentProps } from "astro/types";
import { beforeEach, describe, expect, it } from "vitest";

import Post from "@/layouts/Post.astro";
import { renderAstro } from "@/testutil";

const IMAGE = "https://synnax.nyc3.cdn.digitaloceanspaces.com/docs/blog/a-post/og.png";

type Frontmatter = ComponentProps<typeof Post>["frontmatter"];

const FRONTMATTER: Frontmatter = {
  title: "A post",
  description: "About a post.",
  published: new Date("2024-10-15"),
};

const render = (
  frontmatter: Partial<Frontmatter> = {},
  path: string = "/blog/a-post",
): Promise<Document> =>
  renderAstro(Post, {
    request: new Request(new URL(path, "https://www.synnaxlabs.com")),
    props: { headings: [], frontmatter: { ...FRONTMATTER, ...frontmatter } },
  });

const attr = (doc: Document, selector: string, name: string): string | null =>
  doc.querySelector(selector)?.getAttribute(name) ?? null;

describe("Post", () => {
  // The Desktop card reads the size of a CDN image.
  beforeEach(() => {
    stubImageSize(3840, 2400);
  });

  it.each(["/blog/a-post", "/blog/a-post/"])(
    "should give %s one canonical URL on the website",
    async (path) => {
      const doc = await render({}, path);
      const url = "https://www.synnaxlabs.com/blog/a-post";
      expect(attr(doc, 'link[rel="canonical"]', "href")).toBe(url);
      expect(attr(doc, 'meta[property="og:url"]', "content")).toBe(url);
      expect(attr(doc, 'link[type="text/markdown"]', "href")).toBe("/blog/a-post.md");
    },
  );

  it("should link the breadcrumb to the index and to the post", async () => {
    const links = (await render()).querySelectorAll<HTMLAnchorElement>(
      ".article-top a",
    );
    expect([...links].map((a) => [a.textContent, a.getAttribute("href")])).toEqual([
      ["Blog", "/blog"],
      ["A post", "/blog/a-post"],
    ]);
  });

  it("should separate the segments of the breadcrumb", async () => {
    const separators = (await render()).querySelectorAll(".lyra-breadcrumb__separator");
    expect(separators).toHaveLength(1);
  });

  it("should show the day the post was published", async () => {
    const time = (await render()).querySelector("article time")!;
    expect(time.getAttribute("datetime")).toBe("2024-10-15");
    expect(time.textContent.trim()).toBe("Oct 15, 2024");
  });

  it("should describe the post to search engines", async () => {
    const doc = await render({
      heading: "`A` </script> post",
      author: "Ada Lovelace",
      authorLink: "https://example.com/ada",
    });
    const script = doc.querySelector('script[type="application/ld+json"]')!;
    expect(script.textContent).not.toContain("<");
    expect(JSON.parse(script.textContent)).toMatchObject({
      "@type": "BlogPosting",
      headline: "A </script> post",
      description: "About a post.",
      datePublished: "2024-10-15",
      url: "https://www.synnaxlabs.com/blog/a-post",
      author: { "@type": "Person", name: "Ada Lovelace" },
    });
    expect(attr(doc, 'meta[property="article:author"]', "content")).toBe(
      "Ada Lovelace",
    );
  });

  it("should give link previews the image of the post", async () => {
    const doc = await render({ image: IMAGE });
    expect(attr(doc, 'meta[property="og:image"]', "content")).toBe(IMAGE);
    expect(attr(doc, 'meta[name="twitter:image"]', "content")).toBe(IMAGE);
  });

  it("should link to an engineer before, beside, and after the post", async () => {
    const links = (await render()).querySelectorAll('a[href^="/contact#from-blog"]');
    expect([...links].map((a) => a.getAttribute("href"))).toEqual([
      "/contact#from-blog_intro",
      "/contact#from-blog",
      "/contact#from-blog_outline",
    ]);
  });

  it("should leave the contact link before the post out of the Markdown copy", async () => {
    const doc = await render();
    const url = new URL("https://www.synnaxlabs.com/blog/a-post");
    const markdown = fromPage(doc.documentElement.outerHTML, url);
    expect(markdown).not.toContain("Do you test or operate hardware?");
    expect(markdown).toContain("Larger system?");
  });

  it("should end with a Desktop download that reports the blog as its location", async () => {
    const link = (await render()).querySelector<HTMLAnchorElement>(
      'article a[data-event="desktop_download_clicked"]',
    );
    expect(link?.dataset.location).toBe("blog");
    expect(link?.getAttribute("href")).toBe(
      "https://docs.synnaxlabs.com/releases/desktop/download",
    );
  });

  describe("title", () => {
    const COVER = {
      image: "blog/a-post/cover",
      extension: "jpg",
      alt: "A control room",
      credit: "A credit.",
      lines: ["A post"],
    } satisfies Frontmatter["cover"];

    const titles = (doc: Document): string[] =>
      [...doc.querySelectorAll("h1")].map((h) => h.textContent.trim());

    it("should be the only h1 of the page", async () => {
      expect(titles(await render())).toEqual(["A post"]);
    });

    it("should be the only h1 of a page with a cover", async () => {
      expect(titles(await render({ cover: COVER }))).toEqual(["A post"]);
    });

    it("should stay a heading in the Markdown copy of a post with a cover", async () => {
      const doc = await render({ cover: COVER });
      const url = new URL("https://www.synnaxlabs.com/blog/a-post");
      expect(fromPage(doc.documentElement.outerHTML, url)).toContain("# A post\n");
    });
  });

  it("should give the outline no heading for the download", async () => {
    const headings = (await render()).querySelectorAll("article :is(h1, h2, h3)");
    expect([...headings].map((h) => h.textContent.trim())).toEqual(["A post"]);
  });
});
