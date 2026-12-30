// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { screen } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Toolbar } from "@/platform/toolbar";
import { renderWithConsole } from "@/testutil";

const TABS = ["Data", "Lines", "Axes", "Properties", "Rules"];

const renderHeader = async (width: number, title = "Plot"): Promise<HTMLElement> => {
  await renderWithConsole(
    <div style={{ width }}>
      <Tabs.Frame initialValue="Data">
        <Toolbar.Header>
          <Toolbar.Title>{title}</Toolbar.Title>
          <Flex.Box x align="center" empty>
            <button style={{ width: 98 }}>Copy link</button>
            <Tabs.Selector sizing="content">
              {TABS.map((name) => (
                <Tabs.Tab key={name} itemKey={name}>
                  {name}
                </Tabs.Tab>
              ))}
            </Tabs.Selector>
          </Flex.Box>
        </Toolbar.Header>
      </Tabs.Frame>
    </div>,
  );
  return screen.getByRole("tablist");
};

const right = (el: Element): number => el.getBoundingClientRect().right;

describe("Toolbar.Header with tabs", () => {
  it("should scroll to the last tab when the header is narrow", async () => {
    const strip = await renderHeader(420);
    const header = strip.closest("header");
    assert(header != null);
    expect(right(strip)).toBeLessThanOrEqual(right(header));
    expect(strip.scrollWidth).toBeGreaterThan(strip.clientWidth);
    strip.scrollLeft = strip.scrollWidth;
    const last = screen.getByRole("tab", { name: "Rules" });
    expect(right(last)).toBeLessThanOrEqual(right(strip));
    expect(screen.getByRole("button").offsetWidth).toBe(98);
  });

  it("should shorten a long title before the tabs", async () => {
    const strip = await renderHeader(900, "A plot name that is long ".repeat(8));
    expect(strip.scrollWidth).toBe(strip.clientWidth);
  });
});
