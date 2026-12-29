// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements, text } from "@synnaxlabs/site-common/testutil/hast";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it, vi } from "vitest";

import Releases from "@/layouts/Releases.astro";
import { createContainer } from "@/testutil/container";
import { createReleases } from "@/testutil/releases";
import { ROOT } from "@/util/version";

// Vitest does not compile the MDX of the notes, so one entry with no body stands in.
vi.mock("astro:content", async () => {
  const { default: Content } = await import("@/components/term/Term.astro");
  return {
    getCollection: async () => [{ data: { version: "0.62.0", title: "Notes" } }],
    render: async () => ({ Content }),
  };
});

describe("Releases", () => {
  it("should put each version one heading level below the page", async () => {
    const container = await createContainer(ROOT);
    const html = await container.renderToString(Releases, {
      locals: { releases: createReleases([]) },
    });
    const version = elements(fromHtml(html)).find(({ tagName }) => tagName === "h6");
    expect(text(version!)).toBe("0.62");
    expect(version?.properties.ariaLevel).toBe(2);
  });
});
