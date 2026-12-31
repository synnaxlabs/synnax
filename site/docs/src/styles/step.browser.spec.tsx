// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@synnaxlabs/site-common/article/article.css";

import { resolve, treatment } from "@synnaxlabs/lyra/styletest";
import outline from "@synnaxlabs/site-common/outline/Outline.astro?raw";
import step from "@synnaxlabs/site-common/text/Step.astro?raw";
import { describe, expect, it } from "vitest";
import { render } from "vitest-browser-react";

import { AstroStyle } from "@/testutil/AstroStyle";

describe("steps", () => {
  it("should show the label of a step heading in the text font", async () => {
    const { getByText } = await render(
      <h2>
        <AstroStyle source={step} />
        <span className="step-label">Step 1</span>
      </h2>,
    );
    expect(treatment(getByText("Step 1").element())).toBe("prose");
  });

  it("should show the label of a step in the outline in the text font", async () => {
    const { getByText } = await render(
      <a href="#install" className="on-this-page-item">
        <AstroStyle source={outline} />
        <span className="on-this-page-step">Step 1</span>
      </a>,
    );
    expect(treatment(getByText("Step 1").element())).toBe("prose");
  });

  it("should number the steps of a list in the text font", async () => {
    const { container } = await render(
      <article className="docs-article">
        <ol>
          <li>Open the Console</li>
        </ol>
      </article>,
    );
    const marker = getComputedStyle(container.querySelector("li")!, "::before");
    expect(marker.content).toContain("counter");
    expect(marker.fontFamily).toBe(resolve("var(--pluto-font-family)", "font-family"));
  });
});
