// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { AstroStyle } from "@synnaxlabs/site-common/testutil/AstroStyle";
import { contrast } from "@synnaxlabs/site-common/testutil/contrast";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import source from "@/components/field/Item.astro?raw";

describe("Item", () => {
  it("should keep the mark of a required field readable", async () => {
    const { container } = await render(
      <div style={{ background: "var(--pluto-gray-l0)" }}>
        <AstroStyle source={source} />
        <span className="field__required-mark">Required</span>
      </div>,
    );
    const { backgroundColor } = getComputedStyle(container.querySelector("div")!);
    const { color } = getComputedStyle(
      container.querySelector(".field__required-mark")!,
    );
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
