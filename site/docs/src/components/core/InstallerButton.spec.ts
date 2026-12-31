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

import InstallerButton from "@/components/core/InstallerButton.astro";
import { createRelease, renderWithReleases } from "@/testutil/releases";
import type { Release } from "@/util/releases";

const RELEASES: Release[] = [
  {
    ...createRelease("core/v0.63.0"),
    assets: [
      { name: "synnax-setup-v0.63.0.pkg" },
      { name: "synnax-setup-v0.63.0.exe" },
    ],
  },
];

const DOWNLOAD = "https://github.com/synnaxlabs/synnax/releases/download/core/v0.63.0";

const render = async (os: string, list: Release[]) =>
  fromHtml(await renderWithReleases(InstallerButton, list, { os }), { fragment: true });

describe("Core installer button", () => {
  it.each([
    ["macos", "synnax-setup-v0.63.0.pkg", "v0.63.0 for macOS (Apple silicon)"],
    ["windows", "synnax-setup-v0.63.0.exe", "v0.63.0 for Windows"],
  ])("should offer the installer for %s", async (os, asset, caption) => {
    const tree = await render(os, RELEASES);
    const hrefs = elements(tree).map(({ properties }) => properties.href);
    expect(hrefs).toContain(`${DOWNLOAD}/${asset}`);
    expect(elements(tree).map(text).join(" ")).toContain(caption);
  });

  it("should give no link when the release has no installer", async () => {
    const tree = await render("macos", [createRelease("core/v0.62.1")]);
    expect(elements(tree).some(({ properties }) => properties.href != null)).toBe(
      false,
    );
    expect(elements(tree).map(text).join(" ")).toContain(
      "Synnax v0.62.1 has no installer for macOS",
    );
  });
});
