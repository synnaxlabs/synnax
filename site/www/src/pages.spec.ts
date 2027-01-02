// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { API_HOST } from "@synnaxlabs/site-common/analytics";
import { stubImageSize } from "@synnaxlabs/site-common/testutil/image";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";

import NotFound from "@/pages/404.astro";
import Company from "@/pages/company.astro";
import Contact from "@/pages/contact.astro";
import Index from "@/pages/index.astro";
import Privacy from "@/pages/privacy.astro";
import { GET } from "@/pages/sitemap.xml";
import Sponsorships from "@/pages/sponsorships.astro";
import Terms from "@/pages/terms.astro";
import { renderAstro } from "@/testutil";

import config from "../astro.config";
import vercel from "../vercel.json";

const CDN = "https://synnax.nyc3.cdn.digitaloceanspaces.com/";

const render = (
  page: Parameters<typeof renderAstro>[0],
  path: string,
): Promise<Document> =>
  renderAstro(page, { request: new Request(new URL(path, config.site)) });

const all = <E extends Element>(parent: ParentNode, selector: string): E[] => [
  ...parent.querySelectorAll<E>(selector),
];

/** The places on the page that link to the contact page and name themselves. */
const contactLocations = (doc: Document): string[] =>
  all<HTMLAnchorElement>(doc, 'a[href^="/contact#from-"]').map((a) =>
    a.getAttribute("href")!.replace("/contact#from-", ""),
  );

const cdnImages = (doc: Document): HTMLImageElement[] =>
  all<HTMLImageElement>(doc, "picture img").filter(
    (img) =>
      new URL(img.src, config.site).searchParams.get("href")?.startsWith(CDN) === true,
  );

describe("pages", () => {
  beforeEach(() => {
    stubImageSize(1600, 900);
  });

  describe("home", () => {
    let doc: Document;

    beforeAll(async () => {
      stubImageSize(1600, 900);
      doc = await render(Index, "/");
    });

    describe("navigation", () => {
      it("should link only to sections that exist on the page", () => {
        const ids = new Set(all(doc, "[id]").map((el) => el.id));
        const targets = all(doc, 'a[href^="/#"], a[href^="#"]').map(
          (a) => a.getAttribute("href")!.split("#")[1],
        );
        expect(targets.length).toBeGreaterThan(0);
        for (const target of new Set(targets)) expect(ids).toContain(target);
      });

      it("should keep each section that a redirect opens", () => {
        const targets = vercel.redirects
          .map(({ destination }) => new URL(destination, config.site))
          .filter((url) => url.pathname === "/" && url.hash !== "");
        expect(targets.length).toBeGreaterThan(0);
        for (const { hash } of targets) expect(doc.querySelector(hash)).not.toBeNull();
      });

      it("should number each product card as its section is numbered", () => {
        const number = (el: Element): string => el.textContent.split(" -> ")[0];
        const cards = all<HTMLAnchorElement>(doc, ".product-card");
        expect(cards).toHaveLength(6);
        for (const card of cards) {
          const id = card.getAttribute("href")!.split("#")[1];
          const label = doc.querySelector(`[id="${id}"] .section-label`)!;
          expect(number(card.querySelector(".product-card__title")!)).toBe(
            number(label),
          );
        }
      });
    });

    describe("JavaScript", () => {
      it("should hydrate every island only when it scrolls into view", () => {
        const islands = all(doc, "astro-island");
        expect(islands.length).toBeGreaterThan(0);
        expect(new Set(islands.map((i) => i.getAttribute("client")))).toEqual(
          new Set(["visible"]),
        );
      });

      it("should render the product menu on the server", () => {
        const nav = doc.querySelector("header .nav-links")!;
        expect(nav.closest("astro-island")).toBeNull();
        expect(all(nav, ".product-dropdown .product-card")).toHaveLength(6);
      });
    });

    describe("integrations", () => {
      it("should give each workflow tab a panel", () => {
        const steps = all(doc, ".workflow-tab").map((t) => t.getAttribute("data-step"));
        const panels = all(doc, ".workflow-panel").map((p) =>
          p.getAttribute("data-panel"),
        );
        expect(steps.length).toBeGreaterThan(0);
        expect(steps).toEqual(panels);
      });

      it("should name the vendor of each integration cell", () => {
        const cells = all(doc, ".integration-cell");
        expect(cells.length).toBeGreaterThan(0);
        for (const cell of cells) expect(cell.getAttribute("data-vendor")).toBeTruthy();
      });
    });

    describe("customer quote", () => {
      const quote = (): Element => doc.querySelector("figure.rigetti-quote")!;

      it("should name its speaker", () => {
        expect(quote().querySelector("figcaption")!.textContent).toBe(
          "Carlos Orozco Gonzalez, Rigetti Computing",
        );
      });

      it("should hold one link, to the announcement", () => {
        const links = all<HTMLAnchorElement>(quote(), "a").map((a) => ({
          name: a.textContent.trim(),
          href: a.href,
        }));
        expect(links).toEqual([
          {
            name: "Read the announcement",
            href: "/blog/rigetti",
          },
        ]);
      });
    });

    describe("videos", () => {
      it("should not download or play a video at load", () => {
        const videos = all<HTMLVideoElement>(doc, "video:not(noscript video)");
        expect(videos.length).toBeGreaterThan(0);
        for (const video of videos) {
          expect(video.getAttribute("preload")).toBe("none");
          expect(video.hasAttribute("autoplay")).toBe(false);
        }
      });

      it("should autoplay a copy of each video without JavaScript", () => {
        const lazy = all<HTMLVideoElement>(doc, "video[data-lazy-video]");
        const fallbacks = all<HTMLVideoElement>(doc, "noscript video[autoplay]");
        const src = (v: HTMLVideoElement): string[] =>
          all<HTMLSourceElement>(v, "source").map((s) => s.getAttribute("src")!);
        expect(fallbacks.map(src)).toEqual(lazy.map(src));
      });

      it("should serve every video from the CDN", () => {
        for (const source of all<HTMLSourceElement>(doc, "video source"))
          expect(source.getAttribute("src")).toMatch(/^https:\/\/synnax\.nyc3\.cdn\./);
      });
    });

    describe("images", () => {
      it("should load only the hero screenshot at high priority", () => {
        const eager = all<HTMLImageElement>(doc, 'img[fetchpriority="high"]');
        expect(eager.map((img) => img.alt)).toEqual(["Synnax Console"]);
        expect(eager[0].getAttribute("loading")).toBe("eager");
      });

      it("should load every other CDN image lazily", () => {
        const images = cdnImages(doc).filter((img) => img.alt !== "Synnax Console");
        expect(images.length).toBeGreaterThan(0);
        for (const img of images) expect(img.getAttribute("loading")).toBe("lazy");
      });

      it("should reserve the size of every CDN image", () => {
        for (const img of cdnImages(doc)) {
          expect(img.getAttribute("width")).toMatch(/^\d+$/);
          expect(img.getAttribute("height")).toMatch(/^\d+$/);
        }
      });

      it("should describe every image", () => {
        for (const img of all<HTMLImageElement>(doc, "img"))
          expect(img.getAttribute("alt")).not.toBeNull();
      });
    });

    describe("analytics", () => {
      it("should load PostHog", () => {
        const scripts = all(doc, "script").map((s) => s.textContent);
        expect(scripts.some((s) => s.includes("window.posthog"))).toBe(true);
      });

      it("should link the cookie card to the privacy policy", () => {
        expect(doc.querySelector(".consent a")?.getAttribute("href")).toBe("/privacy");
      });

      it("should tag each download link with its event and location", () => {
        const links = all<HTMLAnchorElement>(
          doc,
          'a[href="https://docs.synnaxlabs.com/releases/desktop/download"]',
        );
        expect(links.map((a) => a.dataset.location)).toEqual([
          "header",
          "drawer",
          "hero",
        ]);
        for (const a of links) expect(a.dataset.event).toBe("desktop_download_clicked");
      });

      it("should name its place in each contact button's link", () => {
        expect(contactLocations(doc)).toEqual([
          "header",
          "drawer",
          "drawer",
          "hero",
          "hero",
        ]);
      });

      it("should offer phones an email with the download link", () => {
        const links = all<HTMLAnchorElement>(doc, 'a[href^="mailto:?"]');
        expect(links.map((a) => a.dataset.location)).toEqual(["drawer", "hero"]);
        for (const a of links) {
          expect(a.dataset.event).toBe("desktop_link_email_clicked");
          expect(new URL(a.href).searchParams.get("body")).toContain(
            "https://docs.synnaxlabs.com/releases/desktop/download",
          );
        }
      });
    });

    describe("structured data", () => {
      const script = (): HTMLScriptElement =>
        doc.querySelector('script[type="application/ld+json"]')!;

      it("should not let the JSON close its script tag", () => {
        expect(script().textContent).not.toContain("<");
      });

      it("should describe the organization with an absolute logo URL", () => {
        const data = JSON.parse(script().textContent) as {
          "@graph": Array<Record<string, unknown>>;
        };
        const organization = data["@graph"].find((n) => n["@type"] === "Organization")!;
        expect(organization.url).toBe("https://www.synnaxlabs.com");
        expect(String(organization.logo)).toMatch(/^https:\/\/www\.synnaxlabs\.com\//);
        const app = data["@graph"].find((n) => n["@type"] === "SoftwareApplication")!;
        expect(app.publisher).toEqual({ "@id": organization["@id"] });
      });
    });
  });

  describe("company", () => {
    it("should load every image lazily", async () => {
      const doc = await render(Company, "/company");
      expect(doc.title).toBe("Company | Synnax");
      const images = cdnImages(doc);
      expect(images.length).toBeGreaterThan(0);
      for (const img of images) expect(img.getAttribute("loading")).toBe("lazy");
    });

    it("should tag its contact button with a location", async () => {
      const doc = await render(Company, "/company");
      expect(contactLocations(doc)).toEqual(["header", "drawer", "drawer", "company"]);
    });
  });

  describe("contact", () => {
    let doc: Document;

    beforeAll(async () => {
      doc = await render(Contact, "/contact");
    });

    it("should render under its own title, with one heading and no section number", () => {
      expect(doc.title).toBe("Contact | Synnax");
      expect(all(doc, "h1").map((h) => h.textContent.trim())).toEqual([
        "Talk to an engineer",
      ]);
      expect(doc.querySelector(".contact-label")).toBeNull();
    });

    it("should link the email address", () => {
      expect(doc.querySelector(".contact-email")?.getAttribute("href")).toBe(
        "mailto:info@synnaxlabs.com",
      );
    });
  });

  describe("sponsorships", () => {
    let doc: Document;

    beforeAll(async () => {
      stubImageSize(1600, 900);
      doc = await render(Sponsorships, "/sponsorships");
    });

    it("should tag each contact link with its own location", () => {
      expect(contactLocations(doc)).toEqual([
        "header",
        "drawer",
        "drawer",
        "sponsorships",
        "sponsorships_grid",
      ]);
    });

    it("should show each team logo once", () => {
      const names = all<HTMLImageElement>(doc, ".sponsorships img").map((i) => i.alt);
      expect(names).toContain("Rocket Project at UCLA");
      expect(names).toContain("Cincinnati Aerospace Society");
      expect(new Set(names).size).toBe(names.length);
    });

    it("should serve SVG logos as they are and every PNG logo as an optimized picture", () => {
      const svg = doc.querySelector<HTMLImageElement>(
        'img[alt="University of Central Florida"]',
      )!;
      expect(svg.closest("picture")).toBeNull();
      expect(svg.getAttribute("src")).toMatch(/ucf\.svg/);
      const pictures = all<HTMLImageElement>(doc, ".sponsorships img").filter(
        (img) => img !== svg,
      );
      expect(pictures.length).toBeGreaterThan(0);
      for (const img of pictures) {
        const picture = img.closest("picture");
        expect(picture, img.alt).not.toBeNull();
        expect(img.getAttribute("loading"), img.alt).toBe("lazy");
        expect(
          picture!.querySelector('source[type="image/avif"]'),
          img.alt,
        ).not.toBeNull();
      }
      const cdn = doc.querySelector<HTMLImageElement>('img[alt="Florida Rocket Lab"]')!;
      expect(decodeURIComponent(cdn.src)).toContain(`${CDN}landing/images/frl.png`);
    });

    it("should scale a logo by its own factor and leave the rest at 1", () => {
      const scale = (name: string): string | undefined =>
        doc
          .querySelector(`img[alt="${name}"]`)!
          .closest<HTMLElement>("[style*='--logo-scale']")
          ?.style.getPropertyValue("--logo-scale");
      expect(scale("SDSU Rocket Project")).toBe("1.5");
      expect(scale("Icarus Sounding Rocket Program")).toBe("0.75");
      expect(scale("Rocket Project at UCLA")).toBe("1");
    });
  });

  describe("privacy", () => {
    it("should render under its own title", async () => {
      const doc = await render(Privacy, "/privacy");
      expect(doc.title).toBe("Privacy policy | Synnax");
    });
  });

  describe("terms", () => {
    it("should render under its own title", async () => {
      const doc = await render(Terms, "/terms");
      expect(doc.title).toBe("Terms of service | Synnax");
    });
  });

  describe.each([
    ["/", Index],
    ["/404", NotFound],
    ["/company", Company],
    ["/contact", Contact],
    ["/privacy", Privacy],
    ["/sponsorships", Sponsorships],
    ["/terms", Terms],
  ])("accessibility of %s", (path, page) => {
    let doc: Document;

    beforeAll(async () => {
      stubImageSize(1600, 900);
      doc = await render(page, path);
    });

    it("should name every link", () => {
      for (const a of all<HTMLAnchorElement>(doc, "a"))
        expect(a.getAttribute("aria-label") ?? a.textContent.trim(), a.href).not.toBe(
          "",
        );
    });

    it("should not skip a heading level", () => {
      const levels = all(doc, "h1, h2, h3, h4, h5, h6").map((h) =>
        Number(h.tagName[1]),
      );
      expect(levels[0]).toBe(1);
      for (const [i, level] of levels.slice(1).entries())
        expect(level - levels[i], `heading ${i + 2}`).toBeLessThanOrEqual(1);
    });
  });

  describe("sitemap", () => {
    it("should list every page on the site", async () => {
      const response = GET({ site: new URL(config.site!) });
      const xml = await response.text();
      const locs = [...xml.matchAll(/<loc>([^<]+)<\/loc>/g)].map((m) => m[1]);
      const pages = locs.filter((loc) => !loc.includes("/blog/"));
      expect(pages.sort()).toEqual([
        "https://www.synnaxlabs.com/",
        "https://www.synnaxlabs.com/blog",
        "https://www.synnaxlabs.com/company",
        "https://www.synnaxlabs.com/contact",
        "https://www.synnaxlabs.com/privacy",
        "https://www.synnaxlabs.com/sponsorships",
        "https://www.synnaxlabs.com/terms",
      ]);
    });
  });

  describe("content security policy", () => {
    const sources = (directive: string): string[] => {
      const csp = config.security?.csp;
      if (typeof csp !== "object") throw new Error("the site sets no policy");
      const found = csp.directives?.find((d) => d.startsWith(`${directive} `));
      return found?.split(" ").slice(1) ?? [];
    };

    it("should let the contact form post to Formspree", () => {
      expect(sources("connect-src")).toContain("https://formspree.io");
    });

    it("should let the analytics send events", () => {
      expect(sources("connect-src")).toContain(API_HOST);
    });

    it("should let videos load from the CDN", () => {
      expect(sources("media-src")).toContain(new URL(CDN).origin);
    });
  });
});
