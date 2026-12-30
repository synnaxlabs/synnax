// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Logo } from "@/logo";
import { Status } from "@/status";
import { computed, renderThemed } from "@/styletest";

describe("Logo.Mark", () => {
  it("should be a circle larger than its icon", async () => {
    const { container } = await renderThemed(<Logo.Mark data-testid="mark" />);
    const mark = container.querySelector("[data-testid=mark]")!.getBoundingClientRect();
    const icon = container.querySelector("svg")!.getBoundingClientRect();
    expect(mark.width).toBe(mark.height);
    expect(icon.height).toBeLessThan(mark.height);
    expect(icon.left + icon.width / 2).toBeCloseTo(mark.left + mark.width / 2, 0);
  });

  it("should give up its margin in an orbital", async () => {
    const { container } = await renderThemed(
      <Status.Orbital core={<Logo.Mark data-testid="mark" />} />,
    );
    const mark = container.querySelector("[data-testid=mark]")!;
    expect(computed(mark, "margin")).toBe("0px");
  });
});
