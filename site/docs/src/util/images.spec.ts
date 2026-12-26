// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import CdnPicture from "@synnaxlabs/site-common/CdnPicture.astro";
import { elements } from "@synnaxlabs/site-common/testutil/hast";
import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { experimental_AstroContainer as AstroContainer } from "astro/container";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import { IMAGES } from "@/util/images";

describe("IMAGES", () => {
  it("should let Vercel resize to every width a picture requests", async () => {
    stubImageSize(1600, 1000);
    const container = await AstroContainer.create();
    const html = await container.renderToString(CdnPicture, {
      props: {
        src: `https://${IMAGES.domains[0]}/docs/shot.png`,
        alt: "Shot",
        sizes: "100vw",
      },
    });
    const widths = elements(fromHtml(html, { fragment: true }))
      .filter(({ properties }) => properties.srcSet != null)
      .flatMap(({ properties }) => String(properties.srcSet).split(","))
      .map((entry) => {
        const [url, descriptor] = entry.trim().split(" ");
        const w = new URL(url, "https://docs.synnaxlabs.com").searchParams.get("w");
        expect(`${w}w`).toBe(descriptor);
        return Number(w);
      });
    expect(new Set(widths)).toEqual(new Set([640, 960, 1280]));
    for (const width of widths) expect(IMAGES.sizes).toContain(width);
  });
});
