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

import source from "@/layouts/Post.astro?raw";

describe("Post", () => {
  it("should keep the contact link of the download box readable", async () => {
    const { container } = await render(
      <div className="blog-download">
        <AstroStyle source={source} />
        <p className="blog-download__contact">
          <a href="#contact">Talk to an engineer</a>
        </p>
      </div>,
    );
    const { backgroundColor } = getComputedStyle(
      container.querySelector(".blog-download")!,
    );
    const { color } = getComputedStyle(container.querySelector("a")!);
    expect(contrast(color, backgroundColor)).toBeGreaterThanOrEqual(4.5);
  });
});
