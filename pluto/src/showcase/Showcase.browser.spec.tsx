// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";
import { DISPLAY, Showcase } from "@/showcase";
import { render } from "@/testutil";

describe("Showcase", () => {
  afterEach(() => localStorage.clear());

  it.each(DISPLAY)("should render a section for the %s option", (key) => {
    localStorage.setItem("display", JSON.stringify([key]));
    const { unmount } = render(
      <Custom.MotionProvider>
        <Showcase />
      </Custom.MotionProvider>,
    );
    const headings = screen
      .queryAllByRole("heading", { level: 3 })
      .map((h) => h.textContent);
    expect(headings).not.toHaveLength(0);
    expect(headings).not.toContain("No components selected");
    unmount();
  });

  it("should not count a stored key that has no section", () => {
    localStorage.setItem("display", JSON.stringify(["text", "nav"]));
    const { unmount } = render(
      <Custom.MotionProvider>
        <Showcase />
      </Custom.MotionProvider>,
    );
    expect(screen.getByText(`1 of ${DISPLAY.length} selected`)).toBeTruthy();
    unmount();
  });
});
