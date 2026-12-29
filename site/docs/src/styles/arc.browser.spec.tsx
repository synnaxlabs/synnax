// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { tokens } from "@synnaxlabs/arc";
import { color } from "@synnaxlabs/site-common/shiki";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { contrast } from "@/testutil/contrast";

// CSS sets the color of a comment.
const { comment: _, ...arcTokens } = tokens;

describe("Arc code", () => {
  // The code block of each theme.
  describe.each([
    ["light", "#f6f7f9"],
    ["dark", "#0a0b0d"],
  ])("in %s", (colorScheme, surface) => {
    it.each(Object.entries(arcTokens))(
      "should keep a token of type %s readable",
      async (_, token) => {
        const { container } = await render(
          <code style={{ colorScheme }}>
            <span style={{ color: color(token) }}>x</span>
          </code>,
        );
        const span = getComputedStyle(container.querySelector("span")!);
        expect(contrast(span.color, surface)).toBeGreaterThanOrEqual(4.5);
      },
    );
  });
});
