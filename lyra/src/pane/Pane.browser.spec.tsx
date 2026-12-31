// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Pane } from "@/pane";
import { computed, renderThemed, resolve } from "@/styletest";

describe("Pane.Disclosure", () => {
  it("should point its caret right while closed and down while open", async () => {
    const { container } = await renderThemed(
      <Pane.Disclosure>
        <Pane.Summary>Not seeing your hardware?</Pane.Summary>
        <Pane.Item>Check the cable.</Pane.Item>
      </Pane.Disclosure>,
    );
    const caret = container.querySelector(".lyra-caret-disclosure")!;
    const turned = (degrees: number): string =>
      resolve(`rotate(${degrees}deg) scale(0.8)`, "transform");
    expect(computed(caret, "transform")).toBe(turned(90));
    container.querySelector("details")!.open = true;
    expect(computed(caret, "transform")).toBe(turned(180));
  });
});
