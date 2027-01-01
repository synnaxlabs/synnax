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
import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { experimental_AstroContainer } from "astro/container";
import type { ComponentProps } from "astro/types";
import type { Element, Root } from "hast";
import { fromHtml } from "hast-util-from-html";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import { CDN } from "../media/cdn";
import { elements, withClass } from "../testutil/hast";
import { Hero } from ".";
import linePlots from "./stills/console/line-plots/hero.json";
import schematics from "./stills/console/schematics/hero.json";

/** The classes of the hero's root element. */
const classes = (root: Root): unknown =>
  withClass(root, "docs-hero")[0].properties.className;

// The CDN URL of each image, read from the URL of its transform.
const images = (node: Root | Element): unknown[] =>
  elements(node)
    .filter((child) => child.tagName === "img")
    .map((img) => {
      const src = String(img.properties.src);
      return (
        new URL(src, "https://docs.synnaxlabs.com").searchParams.get("href") ?? src
      );
    });

const alts = (node: Root | Element): unknown[] =>
  elements(node)
    .filter((child) => child.tagName === "img")
    .map((img) => img.properties.alt);

let container: experimental_AstroContainer;

beforeAll(async () => {
  container = await experimental_AstroContainer.create();
  container.addServerRenderer({ name: "@astrojs/react", renderer: reactRenderer });
});

beforeEach(() => {
  stubImageSize(3840, 2400);
});

const render = async (props: ComponentProps<typeof Hero.Hero>): Promise<Root> =>
  fromHtml(await container.renderToString(Hero.Hero, { props }), { fragment: true });

describe("Hero.Hero", () => {
  describe("still", () => {
    it("should show the version of the still that Studio recorded", async () => {
      const root = await render({
        still: "console/schematics/hero",
        layout: "bleed",
        tone: "deep",
        palette: "violet-pink",
        alt: "A hero",
      });
      expect(images(root)).toEqual([
        CDN.url(
          `console/schematics/hero/${schematics.version}/window`,
          "webp",
          "light",
        ),
      ]);
      expect(classes(root)).toEqual(["docs-hero", "bleed", "deep"]);
    });

    it("should name the still with its alt text", async () => {
      const root = await render({
        still: "console/schematics/hero",
        layout: "bleed",
        tone: "deep",
        palette: "violet-pink",
        alt: "A schematic",
      });
      expect(alts(root)).toEqual(["A schematic"]);
    });

    it("should throw on a still that Studio did not record", async () => {
      await expect(
        render({
          still: "console/missing/hero",
          layout: "bleed",
          tone: "soft",
          palette: "teal-blue",
          alt: "A hero",
        }),
      ).rejects.toThrow(
        "no hero still console/missing/hero: add a hero entry to studio/videos.ts and run pnpm batch",
      );
    });

    it("should lift the toolbar of a layered still out of the window", async () => {
      const root = await render({
        still: "console/line-plots/hero",
        layout: "layered",
        tone: "deep",
        palette: "blue-violet",
        alt: "A hero",
      });
      const [toolbar] = withClass(root, "toolbar");
      expect(images(toolbar)).toEqual([
        CDN.url(`console/line-plots/hero/${linePlots.version}/window`, "webp", "light"),
      ]);
      expect(alts(toolbar)).toEqual([""]);
    });

    it("should throw on a layered still with no toolbar", async () => {
      await expect(
        render({
          still: "console/schematics/hero",
          layout: "layered",
          tone: "deep",
          palette: "violet-pink",
          alt: "A hero",
        }),
      ).rejects.toThrow(
        "the console/schematics/hero still records no toolbar for the layered layout",
      );
    });
  });

  describe("priority", () => {
    const loading = async (priority?: boolean): Promise<unknown[][]> => {
      const root = await render({
        still: "console/line-plots/hero",
        layout: "layered",
        tone: "deep",
        palette: "blue-violet",
        alt: "A hero",
        priority,
      });
      return elements(root)
        .filter((child) => child.tagName === "img")
        .map((img) => [img.properties.loading, img.properties.fetchPriority]);
    };

    it("should load the images when they near the view by default", async () => {
      expect(await loading()).toEqual([
        ["lazy", undefined],
        ["lazy", undefined],
      ]);
    });

    it("should load the images first with priority", async () => {
      expect(await loading(true)).toEqual([
        ["eager", "high"],
        ["eager", "high"],
      ]);
    });

    it("should load an inset hero when it nears the view, with priority too", async () => {
      // MDX does not check the types of its props, so a page can pass both.
      const props = {
        still: "console/schematics/hero",
        layout: "framed",
        inset: true,
        palette: "green-blue",
        alt: "A hero",
        priority: true,
      } as const;
      const [img] = elements(await render(props)).filter(
        (child) => child.tagName === "img",
      );
      expect(img.properties.loading).toBe("lazy");
      expect(img.properties.fetchPriority).toBeUndefined();
    });
  });

  describe("inset", () => {
    it("should mark the hero inset instead of a tone", async () => {
      const root = await render({
        still: "console/schematics/hero",
        layout: "framed",
        inset: true,
        palette: "green-blue",
        alt: "A hero",
      });
      expect(classes(root)).toEqual(["docs-hero", "framed", "inset"]);
    });

    it("should throw on a layered inset hero", async () => {
      await expect(
        render({
          still: "console/line-plots/hero",
          layout: "layered",
          inset: true,
          palette: "blue-violet",
          alt: "A hero",
        }),
      ).rejects.toThrow(
        "the console/line-plots/hero hero cannot be both layered and inset",
      );
    });
  });

  describe("media", () => {
    it("should show an image that Studio did not capture", async () => {
      const root = await render({
        image: "releases/0-49-0/thumbnail",
        extension: "webp",
        themed: false,
        layout: "framed",
        tone: "soft",
        palette: "teal-violet",
        alt: "A hero",
      });
      expect(images(root)).toEqual([CDN.url("releases/0-49-0/thumbnail", "webp")]);
      expect(classes(root)).toEqual(["docs-hero", "framed", "soft", "media"]);
    });

    it("should show a docs video", async () => {
      const root = await render({
        video: "releases/0-57-0/panels",
        layout: "framed",
        tone: "deep",
        palette: "blue-violet",
        alt: "Switch panels",
      });
      expect(withClass(root, "docs-video")).toHaveLength(1);
      expect(images(root)).toEqual([]);
      const [video] = elements(root).filter((child) => child.tagName === "video");
      expect(video.properties.ariaLabel).toBe("Switch panels");
    });
  });
});
