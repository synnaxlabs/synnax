// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import inter from "@fontsource-variable/inter/files/inter-latin-standard-normal.woff2";
import { theme } from "@synnaxlabs/lyra/theme";
import { describe, expect, it } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { recordFontLoads, renderAether } from "@/testutil/internal";

describe("theming.Provider", () => {
  it("adds each font to the document when it runs on the main thread", async () => {
    const family = "Main Thread Inter";
    const loads = recordFontLoads();
    renderAether(aetherTest.Leaf, {
      state: {},
      theming: {
        theme: theme.SYNNAX_LIGHT,
        fontURLs: [{ name: family, url: inter, tabular: true }],
      },
    });
    // A busy runner can take more than a poll's timeout to load the file.
    await expect.poll(() => loads.length).toBe(1);
    await Promise.allSettled(loads);
    await expect
      .poll(() =>
        Array.from(document.fonts).some(
          (f) => f.family.includes(family) && f.status === "loaded",
        ),
      )
      .toBe(true);
  });

  it("deletes the fonts it added from the document when it is deleted", async () => {
    const family = "Deleted Inter";
    const hasFamily = (): boolean =>
      Array.from(document.fonts).some((f) => f.family.includes(family));
    const loads = recordFontLoads();
    const h = renderAether(aetherTest.Leaf, {
      state: {},
      theming: {
        theme: theme.SYNNAX_LIGHT,
        fontURLs: [{ name: family, url: inter }],
      },
    });
    await expect.poll(() => loads.length).toBe(1);
    await Promise.allSettled(loads);
    await expect.poll(hasFamily).toBe(true);
    h.unmount();
    expect(hasFamily()).toBe(false);
  });

  it("drops a font that loads after the provider is deleted", async () => {
    const family = "Late Inter";
    const loads = recordFontLoads();
    const h = renderAether(aetherTest.Leaf, {
      state: {},
      theming: {
        theme: theme.SYNNAX_LIGHT,
        fontURLs: [{ name: family, url: inter }],
      },
    });
    await expect.poll(() => loads.length).toBe(1);
    h.unmount();
    await Promise.allSettled(loads);
    expect(Array.from(document.fonts).some((f) => f.family.includes(family))).toBe(
      false,
    );
  });
});
