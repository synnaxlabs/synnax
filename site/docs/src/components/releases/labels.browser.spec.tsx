// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/components/releases/labels.css";

import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { contrast } from "@/testutil/contrast";

describe("release labels", () => {
  // The darkest green of the theme reads at 4.1 to 1 on the page.
  it.each([
    ["breaking-changes", 4.5],
    ["no-breaking-changes", 4],
  ])("should keep %s readable", async (name, ratio) => {
    const { container } = await render(
      <div className="release" style={{ background: "var(--pluto-gray-l0)" }}>
        <small className={name}>Breaking changes</small>
      </div>,
    );
    const { color } = getComputedStyle(container.querySelector("small")!);
    const { backgroundColor } = getComputedStyle(container.querySelector(".release")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(ratio);
  });
});
