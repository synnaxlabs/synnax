// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { screen } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Toolbar } from "@/platform/toolbar";
import { renderWithConsole } from "@/testutil";

const LONG_NAME = "A visualization name that is much too long to fit ".repeat(4).trim();

const LONG_FACT = "A panel name that is much too long to fit ".repeat(4).trim();

const renderCard = async (
  name: string,
  fact: string = "Hot-fire +2",
): Promise<HTMLElement> => {
  await renderWithConsole(
    <Toolbar.Card glyph={<span>G</span>} name={name} fact={fact}>
      <Toolbar.CardSection>Facts</Toolbar.CardSection>
    </Toolbar.Card>,
  );
  return screen.getByText(name);
};

describe("Toolbar.Card", () => {
  it("should shorten a long name and keep the fact whole", async () => {
    const name = await renderCard(LONG_NAME);
    const fact = screen.getByText("Hot-fire +2");
    const head = name.parentElement;
    assert(head != null);
    expect(name.scrollWidth).toBeGreaterThan(name.clientWidth);
    expect(computed(name, "text-overflow")).toBe("ellipsis");
    expect(fact.scrollWidth).toBe(fact.clientWidth);
    expect(fact.getBoundingClientRect().right).toBeLessThanOrEqual(
      head.getBoundingClientRect().right,
    );
  });

  it("should keep half of the head for the name when the fact is long", async () => {
    const name = await renderCard(LONG_NAME, LONG_FACT);
    const fact = screen.getByText(LONG_FACT);
    const head = name.parentElement;
    assert(head != null);
    const headWidth = head.getBoundingClientRect().width;
    expect(fact.getBoundingClientRect().width).toBeLessThanOrEqual(headWidth / 2);
    expect(name.getBoundingClientRect().width).toBeGreaterThan(headWidth / 3);
    expect(fact.getBoundingClientRect().right).toBeLessThanOrEqual(
      head.getBoundingClientRect().right,
    );
  });

  it("should draw a divider over each section", async () => {
    await renderCard("Tank pressures");
    const section = screen.getByText("Facts");
    expect(computed(section, "border-top-style")).toBe("solid");
    expect(computed(section, "border-top-color")).toBe(
      resolve("var(--pluto-gray-l4)", "border-top-color"),
    );
  });
});
