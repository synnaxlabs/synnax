// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import type { ComponentProps } from "astro/types";
import { describe, expect, it } from "vitest";

import { Releases as Components } from "@/components/releases";
import { createRelease, renderWithReleases } from "@/testutil/releases";
import type { Release } from "@/util/releases";

const RELEASES: Release[] = [
  createRelease("core/v0.62.1"),
  createRelease("core/v0.61.4"),
  createRelease("driver/v0.62.0"),
  createRelease("driver/v0.61.5"),
];

const render = async (
  props: Omit<ComponentProps<typeof Components.Code>, "lang">,
): Promise<string> =>
  await renderWithReleases(Components.Code, RELEASES, { lang: "text", ...props });

describe("Code", () => {
  it("should build the code from the documented and previous releases", async () => {
    const text = await render({
      code: ({ current, previous }) =>
        `${current.version} ${current.train} ${previous.version} ${previous.train}`,
    });
    expect(text).toContain("0.62.1 0.62 0.61.4 0.61");
  });

  it("should use the releases of the product", async () => {
    const text = await render({
      product: "driver",
      code: ({ current }) => current.version,
    });
    expect(text).toContain("0.62.0");
  });
});
