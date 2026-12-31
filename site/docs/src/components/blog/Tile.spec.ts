// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import reactRenderer from "@astrojs/react/server.js";
import { elements } from "@synnaxlabs/site-common/testutil/hast";
import { experimental_AstroContainer } from "astro/container";
import { readFileSync } from "fs";
import { fromHtml } from "hast-util-from-html";
import path from "path";
import { beforeAll, describe, expect, it } from "vitest";

import ArcTile from "@/components/blog/ArcTile.astro";
import DesktopTile from "@/components/blog/DesktopTile.astro";
import HmiTile from "@/components/blog/HmiTile.astro";
import LabJackTile from "@/components/blog/LabJackTile.astro";
import OneBillionRowsTile from "@/components/blog/OneBillionRowsTile.astro";
import RigettiTile from "@/components/blog/RigettiTile.astro";

const TILES = {
  ArcTile,
  DesktopTile,
  HmiTile,
  LabJackTile,
  OneBillionRowsTile,
  RigettiTile,
};

const BLOG = path.resolve(import.meta.dirname, "../../docs");

const postPublished = (href: string): string => {
  const source = readFileSync(path.join(BLOG, href, "index.mdx"), "utf8");
  const match = /^published:\s*"([^"]+)"/m.exec(source);
  if (match == null) throw new Error(`${href} has no published date`);
  return match[1];
};

let container: experimental_AstroContainer;

beforeAll(async () => {
  container = await experimental_AstroContainer.create();
  container.addServerRenderer({ name: "@astrojs/react", renderer: reactRenderer });
});

describe("blog tiles", () => {
  it.each(Object.entries(TILES))(
    "%s should show the published date of its post",
    async (_, Tile) => {
      const html = await container.renderToString(Tile);
      const nodes = elements(fromHtml(html, { fragment: true }));
      const href = nodes.find((n) => n.tagName === "a")?.properties.href;
      const time = nodes.find((n) => n.tagName === "time")?.properties.dateTime;
      expect(typeof href).toBe("string");
      expect(time).toBe(postPublished(href as string));
    },
  );
});
