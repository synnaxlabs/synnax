// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import axe from "axe-core";
import { JSDOM } from "jsdom";
import { describe, expect, it } from "vitest";

import Reference from "@/layouts/Reference.astro";
import { OPTIONS, violations } from "@/testutil/axe";
import { createContainer } from "@/testutil/container";

const ORIGIN = "https://docs.synnaxlabs.com";
const ROUTE = "/reference/channels/create";

describe("accessibility of the page layout", () => {
  it("should pass axe on a reference page", async () => {
    const container = await createContainer(ORIGIN);
    const html = await container.renderToString(Reference, {
      partial: false,
      request: new Request(new URL(ROUTE, ORIGIN)),
      props: {
        headings: [{ depth: 2, slug: "calculated", text: "Calculated channels" }],
        frontmatter: {
          title: "Create channels",
          description: "Create channels.",
          url: ROUTE,
          breadcrumbHidden: false,
          onThisPageHidden: false,
        },
      },
      slots: { default: '<h2 id="calculated">Calculated channels</h2>' },
    });
    const { window } = new JSDOM(html, {
      url: `${ORIGIN}${ROUTE}`,
      runScripts: "outside-only",
    });
    window.eval(axe.source);
    const results = await window.axe.run(window.document, OPTIONS);
    expect(violations(results)).toEqual([]);
  });
});
