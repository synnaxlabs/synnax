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
import { withClass } from "@synnaxlabs/site-common/testutil/hast";
import { experimental_AstroContainer } from "astro/container";
import type { Element } from "hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import AuthorPhoto from "@/components/blog/AuthorPhoto.astro";

const render = async (src: string): Promise<Element> => {
  const container = await experimental_AstroContainer.create();
  const props = { src, alt: "Ada Lovelace" };
  const html = await container.renderToString(AuthorPhoto, { props });
  const [photo] = withClass(fromHtml(html, { fragment: true }), "blog-author__photo");
  return photo;
};

describe("AuthorPhoto", () => {
  it("should resize a photo on the CDN, with no recorded size", async () => {
    const { properties } = await render(`${CDN.ROOT}/blog/ada.png`);
    const src = new URL(String(properties.src), "https://www.synnaxlabs.com");
    expect(src.searchParams.get("href")).toBe(`${CDN.ROOT}/blog/ada.png`);
    expect(src.searchParams.get("w")).toBe("150");
    expect(src.searchParams.get("fit")).toBe("outside");
    expect(properties.alt).toBe("Ada Lovelace");
  });

  it("should show a photo on another host as it is", async () => {
    const { properties } = await render("https://example.com/ada.png");
    expect(properties.src).toBe("https://example.com/ada.png");
  });
});
