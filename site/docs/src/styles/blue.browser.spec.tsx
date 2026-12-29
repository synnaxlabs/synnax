// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { Button } from "@synnaxlabs/lyra/button";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { contrast } from "@/testutil/contrast";

describe("blue text and buttons", () => {
  // The page, a chip of code, and an Enterprise badge of each theme.
  it.each([
    ["light", "#fdfdff"],
    ["light", "#eff1f4"],
    ["light", "#edf2fb"],
    ["dark", "#040506"],
    ["dark", "#111315"],
    ["dark", "#080e16"],
  ])("should keep a link readable in %s on %s", async (colorScheme, surface) => {
    const { container } = await render(
      <a style={{ colorScheme }} href="#guide">
        the guide
      </a>,
    );
    const { color } = getComputedStyle(container.querySelector("a")!);
    expect(contrast(color, surface)).toBeGreaterThanOrEqual(4.5);
  });

  // The theme's own color passes in light but not in dark.
  it("should set white text on a filled button", async () => {
    const { container } = await render(
      <Button.Button variant="filled">Download</Button.Button>,
    );
    const { color, backgroundColor } = getComputedStyle(
      container.querySelector("button")!,
    );
    expect(color).toBe("rgb(255, 255, 255)");
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
