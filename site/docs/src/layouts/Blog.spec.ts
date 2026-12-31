// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, text, withClass } from "@synnaxlabs/site-common/testutil/hast";
import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { fromPage } from "@synnaxlabs/site-common/util/markdown";
import type { Element } from "hast";
import { fromHtml } from "hast-util-from-html";
import { beforeEach, describe, expect, it } from "vitest";

import Blog from "@/layouts/Blog.astro";
import { createContainer } from "@/testutil/container";
import { type Release, Releases } from "@/util/releases";

const RELEASES: Release[] = [
  {
    tag_name: "core/v0.60.0",
    prerelease: false,
    draft: false,
    published_at: null,
    assets: [],
  },
  {
    tag_name: "desktop/v1.0.0",
    prerelease: false,
    draft: false,
    published_at: null,
    assets: [],
  },
];

const listing = async (): Promise<Response> => new Response(JSON.stringify(RELEASES));

// The Desktop band reads the size of a CDN image.
beforeEach(() => {
  stubImageSize(3840, 2400);
});

const IMAGE = "https://synnax.nyc3.cdn.digitaloceanspaces.com/docs/blog/a-post/og.png";

const renderHtml = async (
  path: string,
  fetch: typeof globalThis.fetch = listing,
  image?: string,
): Promise<string> => {
  const container = await createContainer("https://docs.synnaxlabs.com");
  const releases = new Releases({ fetch });
  return await container.renderToString(Blog, {
    locals: { releases },
    request: new Request(new URL(path, "https://docs.synnaxlabs.com")),
    props: {
      headings: [],
      frontmatter: {
        title: "A post",
        description: "A post.",
        published: new Date("2024-10-15"),
        image,
      },
    },
  });
};

const renderPost = async (...args: Parameters<typeof renderHtml>): Promise<Element[]> =>
  elements(fromHtml(await renderHtml(...args), { fragment: true }));

const previewImage = (nodes: Element[], key: string): unknown =>
  nodes.find(
    ({ tagName, properties }) =>
      tagName === "meta" && (properties.property === key || properties.name === key),
  )?.properties.content;

const segmentHrefs = async (path: string): Promise<unknown[]> =>
  (await renderPost(path))
    .filter(({ properties: { className } }) =>
      Array.isArray(className) ? className.includes("lyra-breadcrumb__segment") : false,
    )
    .map(({ properties: { href } }) => href);

describe("Blog", () => {
  it.each(["/blog/a-post", "/blog/a-post/"])(
    "should link one breadcrumb segment per path segment at %s",
    async (path) => {
      expect(await segmentHrefs(path)).toEqual(["/blog", "/blog/a-post"]);
    },
  );

  it("should show the day the post was published", async () => {
    const time = (await renderPost("/blog/a-post")).find(
      ({ tagName }) => tagName === "time",
    );
    expect(time?.properties.dateTime).toBe("2024-10-15");
    expect(time == null ? null : text(time)).toBe("Oct 15, 2024");
  });

  it("should end with a Desktop download that reports the blog as its location", async () => {
    const tracked = (await renderPost("/blog/a-post")).filter(
      ({ properties }) => properties.dataEvent === "desktop_download_clicked",
    );
    expect(tracked).toHaveLength(2);
    expect(tracked.map(({ properties }) => properties.dataLocation)).toEqual([
      "blog",
      "blog",
    ]);
  });

  it("should put the date in the row of the breadcrumb, so it covers no text", async () => {
    const html = await renderHtml("/blog/a-post");
    const [row] = withClass(fromHtml(html, { fragment: true }), "article-top");
    expect(elements(row).map(({ tagName }) => tagName)).toContain("time");
  });

  it("should link to an engineer before, beside, and after the post", async () => {
    const links = (await renderPost("/blog/a-post")).filter(
      ({ properties }) => properties.dataEvent === "contact_clicked",
    );
    expect(links.map(({ properties }) => properties.dataLocation)).toEqual([
      "blog_intro",
      "blog",
      "blog_outline",
    ]);
    for (const { properties } of links)
      expect(properties.href).toBe("https://www.synnaxlabs.com/#contact");
  });

  it("should leave the contact link before the post out of the Markdown copy", async () => {
    const path = "/blog/a-post";
    const url = new URL(path, "https://docs.synnaxlabs.com");
    const markdown = fromPage(await renderHtml(path), url);
    expect(markdown).not.toContain("Do you test or operate hardware?");
    expect(markdown).toContain("Larger system?");
  });

  it("should give link previews the image of the post", async () => {
    const post = await renderPost("/blog/a-post", listing, IMAGE);
    expect(previewImage(post, "og:image")).toBe(IMAGE);
    expect(previewImage(post, "twitter:image")).toBe(IMAGE);
  });

  it("should give the outline no heading for the download", async () => {
    const headings = (await renderPost("/blog/a-post")).filter(({ tagName }) =>
      ["h1", "h2", "h3"].includes(tagName),
    );
    expect(headings.map(text)).not.toContain("Try Synnax Desktop");
  });

  it("should keep the contact links but drop the download when GitHub is down", async () => {
    const post = await renderPost("/blog/a-post", async () => {
      throw new Error("GitHub is down");
    });
    expect(post.some(({ tagName }) => tagName === "article")).toBe(true);
    const tracked = post.filter(({ properties }) => properties.dataEvent != null);
    expect(tracked.map(({ properties }) => properties.dataLocation)).toEqual([
      "blog_intro",
      "blog_outline",
    ]);
  });
});
