// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { elements } from "@synnaxlabs/site-common/testutil/hast";
import { fromHtml } from "hast-util-from-html";
import { expect, it } from "vitest";

import Page from "@/components/nav/Page.astro";
import { createContainer } from "@/testutil/container";

it("should name the sidebar", async () => {
  const container = await createContainer("https://docs.synnaxlabs.com");
  const nodes = elements(fromHtml(await container.renderToString(Page)));
  const nav = nodes.find(({ tagName }) => tagName === "nav");
  expect(nav?.properties.ariaLabel).toBe("Reference");
});
