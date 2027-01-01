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
import { describe, expect, it } from "vitest";

import Node from "@/components/reliability/Node.astro";
import { createContainer } from "@/testutil/container";

describe("Node", () => {
  it("should write its note in the color of body text", async () => {
    const container = await createContainer();
    const html = await container.renderToString(Node, {
      props: { name: "Cesium", count: 1200, note: "Time-series engine", share: 1 },
    });
    const note = elements(fromHtml(html, { fragment: true })).find(
      (el) => el.tagName === "small" && text(el) === "Time-series engine",
    );
    expect(note?.properties.style).toContain("color:var(--docs-body-color)");
  });
});
