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

import { Diagram } from "@/components/diagram";
import { contrast } from "@/testutil/contrast";

describe("blue text and buttons", () => {
  // The page, a code block, and a chip of code.
  it.each(["l0", "l1", "l2"])("should keep a link readable on %s", async (level) => {
    const { container } = await render(
      <a style={{ background: `var(--pluto-gray-${level})` }} href="#guide">
        the guide
      </a>,
    );
    const { color, backgroundColor } = getComputedStyle(container.querySelector("a")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });

  // The theme's own color passes in light but not in dark.
  it("should set white text on a filled button", async () => {
    const { container } = await render(
      <Button.Button variant="filled" style={{ outlineColor: "var(--pluto-white)" }}>
        Download
      </Button.Button>,
    );
    const { color, backgroundColor, outlineColor } = getComputedStyle(
      container.querySelector("button")!,
    );
    expect(color).toBe(outlineColor);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });

  it("should keep the authority readable on the controlling bar", async () => {
    const { container } = await render(
      <Diagram.Handoff
        title="Handoff"
        writers={[{ name: "A", authority: [100] }]}
        events={[{ label: "A starts.", reason: "No other writer is open." }]}
      />,
    );
    const bar = container.querySelector(".handoff-diagram__bar--controlling")!;
    const value = bar.querySelector(".handoff-diagram__value")!;
    const { color } = getComputedStyle(value);
    const stops = getComputedStyle(bar).backgroundImage.match(/(color|rgb)\([^)]*\)/g);
    expect(stops).toHaveLength(2);
    stops!.forEach((stop) => {
      expect(contrast(color, stop)).toBeGreaterThanOrEqual(4.5);
    });
  });
});
