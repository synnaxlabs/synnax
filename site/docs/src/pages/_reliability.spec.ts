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
import { fromHtml } from "hast-util-from-html";
import { assert, describe, expect, it, vi } from "vitest";

import Reliability from "@/pages/reliability.astro";
import { createContainer } from "@/testutil/container";
import { createReleases } from "@/testutil/releases";
import type * as reliability from "@/util/reliability";
import { ROOT } from "@/util/version";

// The data of a release can hold no such run, so each list gets one.
vi.mock("@/util/reliability", async (importOriginal) => {
  const data = await importOriginal<typeof reliability>();
  const [run] = data.runs;
  return {
    ...data,
    runs: [...data.runs, { ...run, name: "a flaky test", state: "flaky" }],
    skippedRuns: [
      ...data.skippedRuns,
      { ...run, name: "a skipped test", state: "skipped", message: "No device" },
    ],
  };
});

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

  it("should list the tests that did not pass, with no text styled as code", async () => {
    const container = await createContainer(ROOT);
    const html = await container.renderToString(Reliability, {
      locals: { releases: createReleases([]) },
    });
    const page = elements(fromHtml(html)).find((n) => hasClass(n, "reliability"));
    assert(page != null);
    const all = elements(page);
    const names = all.filter(({ tagName }) => tagName === "a").map(text);
    expect(names).toContain("a flaky test");
    expect(names).toContain("a skipped test");
    expect(all.filter((n) => hasClass(n, "lyra-text--code"))).toEqual([]);
  });
});
