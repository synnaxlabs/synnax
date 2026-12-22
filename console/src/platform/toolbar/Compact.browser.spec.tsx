// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { screen } from "@testing-library/react";
import { assert, describe, expect, it, vi } from "vitest";

import { Nav } from "@/platform/nav";
import { Toolbar } from "@/platform/toolbar";
import { renderWithConsole } from "@/testutil";

const SIZE = 200;

const renderDrawer = async (compact: boolean): Promise<HTMLElement> => {
  await renderWithConsole(
    <Nav.Drawer
      location="bottom"
      size={SIZE}
      hover={false}
      collapsed={false}
      onStopHover={vi.fn()}
    >
      <Toolbar.Content compact={compact}>
        <Toolbar.Header>
          <Toolbar.Title>Settings</Toolbar.Title>
        </Toolbar.Header>
      </Toolbar.Content>
    </Nav.Drawer>,
  );
  const drawer = screen
    .getByRole("banner")
    .closest<HTMLElement>(".console-nav__drawer");
  assert(drawer != null);
  return drawer;
};

describe("Toolbar.Content in the bottom drawer", () => {
  it("should shrink the drawer to the header of a compact toolbar", async () => {
    const drawer = await renderDrawer(true);
    const header = screen.getByRole("banner").offsetHeight;
    expect(header).toBeGreaterThan(0);
    expect(drawer.clientHeight).toBe(header);
  });

  it("should keep the drawer's own size for a toolbar with a body", async () => {
    const drawer = await renderDrawer(false);
    expect(drawer.offsetHeight).toBe(SIZE);
  });
});

describe("Toolbar.Message", () => {
  const LONG = "A resource name that is long ".repeat(6);

  it("should fade before it pushes the actions out of the header", async () => {
    await renderWithConsole(
      <div style={{ width: 480 }}>
        <Toolbar.Header>
          <Toolbar.Title>{LONG}</Toolbar.Title>
          <Flex.Box x align="center" empty>
            <Toolbar.Message>{LONG}</Toolbar.Message>
            <button style={{ width: 72 }}>Copy link</button>
          </Flex.Box>
        </Toolbar.Header>
      </div>,
    );
    const button = screen.getByRole("button").getBoundingClientRect();
    const header = screen.getByRole("banner").getBoundingClientRect();
    expect(button.width).toBe(72);
    expect(button.right).toBeLessThanOrEqual(header.right);
  });
});
