// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { CDN } from "@synnaxlabs/site-common/media/cdn";
import { elements, text, withClass } from "@synnaxlabs/site-common/testutil/hast";
import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { experimental_AstroContainer } from "astro/container";
import type { ComponentProps } from "astro/types";
import type { Element, Root } from "hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import Cover from "@/components/blog/Cover.astro";

const PROPS: ComponentProps<typeof Cover> = {
  image: "blog/post/cover",
  extension: "jpg",
  alt: "A control room",
  credit: "NASA photo C-21873.",
  kicker: "A brief history",
  lines: ["First line?", "Second line?"],
  description: "What the post is about.",
  published: "2026-12-14",
  author: "Ada Lovelace",
  authorImage: "https://example.com/ada.png",
  authorLink: "https://example.com/ada",
};

const render = async (props: ComponentProps<typeof Cover>): Promise<Root> => {
  stubImageSize(1600, 900);
  const container = await experimental_AstroContainer.create();
  return fromHtml(await container.renderToString(Cover, { props }), { fragment: true });
};

const tagged = (node: Root | Element, tag: string): Element[] =>
  elements(node).filter((el) => el.tagName === tag);

const one = (node: Root | Element, name: string): Element => {
  const [el] = withClass(node, name);
  expect(el).toBeDefined();
  return el;
};

describe("Cover", () => {
  it("should set each title line on its own line under the kicker", async () => {
    const root = await render(PROPS);
    expect(text(one(root, "blog-cover__kicker"))).toBe("A brief history");
    const [title] = tagged(root, "h1");
    expect(withClass(title, "blog-cover__line").map(text)).toEqual([
      "First line?",
      "Second line?",
    ]);
  });

  it("should leave out the kicker when the post has none", async () => {
    const root = await render({ ...PROPS, kicker: undefined });
    expect(withClass(root, "blog-cover__kicker")).toEqual([]);
  });

  it("should show the description, the author, and the publish date", async () => {
    const root = await render(PROPS);
    expect(text(one(root, "blog-cover__desc"))).toBe("What the post is about.");
    const [author] = tagged(one(root, "blog-cover__byline"), "a");
    expect(text(author)).toBe("Ada Lovelace");
    expect(author.properties.href).toBe("https://example.com/ada");
    const [time] = tagged(root, "time");
    expect(time.properties.dateTime).toBe("2026-12-14");
    expect(text(time)).toBe("December 14, 2026");
  });

  it("should serve the author photo near the size it shows at", async () => {
    const root = await render(PROPS);
    const photo = one(root, "blog-author__photo");
    expect(photo.properties.width).toBe(150);
    expect(photo.properties.src).not.toBe(PROPS.authorImage);
  });

  it("should load the photo first, unthemed, with its credit", async () => {
    const root = await render(PROPS);
    const photo = one(root, "blog-cover__photo");
    expect(photo.properties.alt).toBe("A control room");
    expect(photo.properties.loading).toBe("eager");
    expect(photo.properties.fetchPriority).toBe("high");
    expect(tagged(root, "source").filter((s) => s.properties.media != null)).toEqual(
      [],
    );
    expect(String(photo.properties.src)).toContain(
      encodeURIComponent(`${CDN.ROOT}/blog/post/cover.jpg`),
    );
    expect(text(one(root, "blog-cover__credit"))).toBe("NASA photo C-21873.");
  });
});
