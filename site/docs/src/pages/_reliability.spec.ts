// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, hasClass } from "@synnaxlabs/site-common/testutil/hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import Reliability from "@/pages/reliability.astro";
import { createContainer } from "@/testutil/container";
import { createReleases } from "@/testutil/releases";
import { ROOT } from "@/util/version";

const HEADING = /^h[1-6]$/;

describe("Reliability", () => {
  it("should put each tile one heading level below its section", async () => {
    const container = await createContainer(ROOT);
    const html = await container.renderToString(Reliability, {
      locals: { releases: createReleases([]) },
    });
    const tiles = elements(fromHtml(html)).filter((n) =>
      hasClass(n, "reliability-tile"),
    );
    expect(tiles.length).toBeGreaterThan(0);
    for (const tile of tiles) {
      const title = elements(tile).find(({ tagName }) => HEADING.test(tagName));
      expect(title?.properties.ariaLevel).toBe(3);
    }
  });
});
