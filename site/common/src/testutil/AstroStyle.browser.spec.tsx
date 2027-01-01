// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { AstroStyle } from "./AstroStyle";

const SOURCE = `---
const { title } = Astro.props;
---

<p class="note"><b>{title}</b></p>

<style lang="css">
    .note :global(b) {
        color: rgb(1, 2, 3);
    }
</style>
`;

describe("AstroStyle", () => {
  it("should apply the styles of the component, global parts included", async () => {
    const { container } = await render(
      <p className="note">
        <AstroStyle source={SOURCE} />
        <b>Title</b>
      </p>,
    );
    const { color } = getComputedStyle(container.querySelector("b")!);
    expect(color).toBe("rgb(1, 2, 3)");
  });

  it("should throw when the component has no style block", () => {
    expect(() => AstroStyle({ source: "<p>Title</p>" })).toThrow("no style block");
  });
});
