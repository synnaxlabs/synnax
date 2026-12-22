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
import type { ComponentProps } from "astro/types";
import { fromHtml } from "hast-util-from-html";
import { describe, expect, it } from "vitest";

import Pickers from "@/components/nav/Pickers.astro";
import { createContainer } from "@/testutil/container";

const options = async (
  props: ComponentProps<typeof Pickers>,
): Promise<Array<string | undefined>> => {
  const container = await createContainer("https://docs.synnaxlabs.com");
  const html = await container.renderToString(Pickers, { props });
  return elements(fromHtml(html, { fragment: true }))
    .filter(({ properties: { role } }) => role === "option")
    .map(({ properties: { dataTabKey } }) => dataTabKey?.toString());
};

describe("Pickers", () => {
  it("should offer nothing on a page with no choice to make", async () => {
    expect(await options({})).toEqual([]);
  });

  it("should offer only the platforms and clients of the page, platforms first", async () => {
    const props = { clients: ["python" as const], platforms: ["Windows" as const] };
    expect(await options(props)).toEqual(["Windows", "python"]);
  });
});
