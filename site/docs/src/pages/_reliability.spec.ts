// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, hasClass, text } from "@synnaxlabs/site-common/testutil/hast";
import type { Root } from "hast";
import { fromHtml } from "hast-util-from-html";
import { beforeAll, describe, expect, it } from "vitest";

import Reliability from "@/pages/reliability.astro";
import { createContainer } from "@/testutil/container";
import { createReleases } from "@/testutil/releases";
import { ROOT } from "@/util/version";

const HEADING = /^h[1-6]$/;

describe("Reliability", () => {
  let root: Root;

  beforeAll(async () => {
    const container = await createContainer(ROOT);
    const html = await container.renderToString(Reliability, {
      locals: { releases: createReleases([]) },
    });
    root = fromHtml(html);
  });

  it("should not mark a count of tests as a heading", () => {
    const names = elements(root)
      .filter(({ tagName }) => HEADING.test(tagName))
      .map((heading) => text(heading).trim());
    expect(names.length).toBeGreaterThan(0);
    expect(names.filter((name) => /^[\d,]+$/.test(name))).toEqual([]);
  });

  // Lyra gives a span the size of the text around it, so a level has no effect there.
  it("should show each count at the size of its level", () => {
    const counts = elements(root).filter(
      (n) => hasClass(n, "lyra-text--code") && /^[\d,]+$/.test(text(n).trim()),
    );
    expect(counts.length).toBeGreaterThan(0);
    expect(counts.filter(({ tagName }) => tagName === "span")).toEqual([]);
  });

  it("should put each tile one heading level below its section", () => {
    const tiles = elements(root).filter((n) => hasClass(n, "reliability-tile"));
    expect(tiles.length).toBeGreaterThan(0);
    for (const tile of tiles) {
      const title = elements(tile).find(({ tagName }) => HEADING.test(tagName));
      expect(title?.properties.ariaLevel).toBe(3);
    }
  });
});
