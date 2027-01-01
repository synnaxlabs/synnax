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

import source from "@/components/blog/Contact.astro?raw";

describe("Contact", () => {
  it("should keep its link readable", async () => {
    const { container } = await render(
      <aside className="blog-contact" style={{ background: "var(--pluto-gray-l0)" }}>
        <AstroStyle source={source} />
        <a href="#contact">Talk to an engineer</a>
      </aside>,
    );
    const { backgroundColor } = getComputedStyle(container.querySelector("aside")!);
    const { color } = getComputedStyle(container.querySelector("a")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
