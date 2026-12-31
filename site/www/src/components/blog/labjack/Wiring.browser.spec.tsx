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

import source from "@/components/blog/labjack/Wiring.astro?raw";

describe("Wiring", () => {
  it.each(["terminal", "caption"])("should keep a %s label readable", async (name) => {
    const { container } = await render(
      <figure style={{ background: "var(--pluto-gray-l0)" }}>
        <AstroStyle source={source} />
        <svg>
          <text className={`labjack-wiring__${name}`}>AIN0</text>
        </svg>
      </figure>,
    );
    const { backgroundColor } = getComputedStyle(container.querySelector("figure")!);
    const { fill } = getComputedStyle(container.querySelector("text")!);
    expect(contrast(fill, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
