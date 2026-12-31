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

import Choice from "@/components/landing/Choice.astro";
import { createContainer } from "@/testutil/container";

describe("Choice", () => {
  it("should title a choice one heading level below the page", async () => {
    const container = await createContainer();
    const html = await container.renderToString(Choice, {
      props: { title: "Install", description: "Set up.", action: "Start", href: "/" },
    });
    const title = elements(fromHtml(html)).find((node) => text(node) === "Install");
    expect(title?.properties.ariaLevel).toBe(2);
  });
});
