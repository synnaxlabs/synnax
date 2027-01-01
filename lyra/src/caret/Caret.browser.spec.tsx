// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { Button } from "@/button";
import { Caret } from "@/caret";
import { computed, renderThemed, resolve } from "@/styletest";
import { Text } from "@/text";

const renderDisclosure = async (open: boolean) => {
  const { container } = await renderThemed(
    <>
      <Caret.Disclosure open={open} />
      <Text.Text level="small">
        <Caret.Disclosure open={open} />
        Fuel
      </Text.Text>
      <Button.Button variant="text" size="tiny" aria-label="Expand">
        <Caret.Disclosure open={open} />
      </Button.Button>
      <Button.Button variant="text" size="large">
        <Caret.Disclosure open={open} />
        Raw payload
      </Button.Button>
    </>,
  );
  return Array.from(container.querySelectorAll(".lyra-caret-disclosure"));
};

describe("Caret.Disclosure", () => {
  it("should have one size and one gray beside any text and in any button", async () => {
    const carets = await renderDisclosure(false);
    expect(carets).toHaveLength(4);
    for (const caret of carets) {
      expect(computed(caret, "width")).toBe(computed(mustAt(carets, 0), "width"));
      expect(computed(caret, "height")).toBe(computed(mustAt(carets, 0), "width"));
      expect(computed(caret, "color")).toBe(resolve("var(--pluto-gray-l9)"));
    }
  });

  it("should point right while closed and down while open", async () => {
    const closed = mustAt(await renderDisclosure(false), 0);
    expect(closed.classList).toContain("lyra--location-right");
    const open = mustAt(await renderDisclosure(true), 0);
    expect(open.classList).toContain("lyra--location-bottom");
  });
});
