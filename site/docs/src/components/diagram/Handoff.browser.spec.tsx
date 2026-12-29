// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/styles/main.css";

import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { Diagram } from "@/components/diagram";
import { contrast } from "@/testutil/contrast";

describe("Handoff", () => {
  it("should keep the authority readable on each end of the controlling bar", async () => {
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
