// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";
import path from "node:path";

import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { sources } from "@/components/blog/hmi/sources";

const POST = path.resolve(
  import.meta.dirname,
  "../../../../pages/blog/history-of-the-hmi/index.mdx",
);

const pane = (id: string): HTMLDetailsElement => {
  const found = document.getElementById(id)?.closest("details");
  if (found == null) throw new Error(`no pane holds ${id}`);
  return found;
};

const click = (el: Element): void => {
  el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
};

describe("sources", () => {
  let stop: () => void;
  let scrollIntoView: Mock<() => void>;

  beforeEach(() => {
    window.history.replaceState(null, "", "/blog/history-of-the-hmi");
    document.body.innerHTML = `
      <p><sup><a href="#source-je1904" id="cite-je1904-1">1</a></sup></p>
      <p><a href="#other-note" id="cite-other">2</a></p>
      <details class="docs-details">
        <summary><h2 id="sources">Sources</h2></summary>
        <ol><li id="source-je1904">Journal of Electricity</li></ol>
      </details>
      <details class="docs-details">
        <summary>Other</summary>
        <p id="other-note">Other note</p>
      </details>
    `;
    scrollIntoView = vi.fn<() => void>();
    for (const id of ["sources", "source-je1904"])
      (document.getElementById(id) as HTMLElement).scrollIntoView = scrollIntoView;
  });

  afterEach(() => stop());

  it("should open the pane when a citation is clicked", () => {
    stop = sources.start();
    click(document.getElementById("cite-je1904-1") as HTMLElement);
    expect(pane("source-je1904").open).toBe(true);
  });

  it("should open the pane with no transition for one frame", async () => {
    stop = sources.start();
    click(document.getElementById("cite-je1904-1") as HTMLElement);
    expect(pane("source-je1904").classList).toContain("hmi-sources--instant");
    await new Promise(requestAnimationFrame);
    expect(pane("source-je1904").classList).not.toContain("hmi-sources--instant");
  });

  it("should open the pane and scroll to the source the URL hash names", () => {
    window.history.replaceState(null, "", "#source-je1904");
    stop = sources.start();
    expect(pane("source-je1904").open).toBe(true);
    expect(scrollIntoView).toHaveBeenCalledOnce();
  });

  it("should open the pane after a page swap", () => {
    stop = sources.start();
    window.history.replaceState(null, "", "#source-je1904");
    document.dispatchEvent(new Event("astro:page-load"));
    expect(pane("source-je1904").open).toBe(true);
  });

  it("should open the pane when the hash changes", () => {
    stop = sources.start();
    window.history.replaceState(null, "", "#sources");
    window.dispatchEvent(new Event("hashchange"));
    expect(pane("sources").open).toBe(true);
  });

  it("should leave other details closed", () => {
    stop = sources.start();
    click(document.getElementById("cite-other") as HTMLElement);
    expect(pane("other-note").open).toBe(false);
  });

  it("should stop listening when stopped", () => {
    stop = sources.start();
    stop();
    click(document.getElementById("cite-je1904-1") as HTMLElement);
    expect(pane("source-je1904").open).toBe(false);
  });
});

// The post numbers its citations and counts its sources by hand.
describe("the history of the HMI post", () => {
  const post = readFileSync(POST, "utf8");
  const listed = [...post.matchAll(/<li id="source-([^"]+)">/g)].map(([, id]) => id);
  const cited = [
    ...post.matchAll(
      /<a href="#source-([^"]+)" id="cite-[^"]+" aria-label="Source (\d+)">(\d+)<\/a>/g,
    ),
  ];

  it("should count every source it lists", () => {
    const count = /<Sources count=\{(\d+)\}>/.exec(post)?.[1];
    expect(listed.length).toBeGreaterThan(0);
    expect(Number(count)).toBe(listed.length);
  });

  it("should number each citation by the place of its source in the list", () => {
    expect(cited.length).toBeGreaterThan(0);
    for (const [, id, label, number] of cited) {
      const place = String(listed.indexOf(id) + 1);
      expect({ id, label, number }).toEqual({ id, label: place, number: place });
    }
  });
});
