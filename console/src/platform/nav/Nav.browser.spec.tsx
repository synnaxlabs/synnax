// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";
import { Nav as Base } from "@synnaxlabs/lyra/nav";
import { render } from "@testing-library/react";
import type { CSSProperties } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Nav } from "@/platform/nav";
import { createConsoleWrapper } from "@/testutil";

const BAR_SIZE = 45;

const RANGES: Nav.Toolbar = {
  key: "range",
  content: <div />,
  icon: <Icon.Range />,
  tooltip: "Ranges",
  name: "ranges",
  keys: ["Alt+R"],
};

describe("platform/nav", () => {
  it("should show the whole key of an item over a drawer that shows on hover", async () => {
    const { wrapper } = await createConsoleWrapper({
      client: null,
      bindings: { [Nav.toggleCommand(RANGES)]: RANGES.keys },
    });
    const style = {
      height: 300,
      "--console-left-drawer-inset-left": `${BAR_SIZE}px`,
    } as CSSProperties;
    const { container } = render(
      <div style={style}>
        <Nav.Bar location="left" size={BAR_SIZE}>
          <Base.Bar.Content align="center">
            <Nav.Menu
              items={RANGES}
              onSelect={vi.fn()}
              onToggle={vi.fn()}
              onPin={vi.fn()}
              onStartHover={vi.fn()}
              onStopHover={vi.fn()}
            />
          </Base.Bar.Content>
        </Nav.Bar>
        <Nav.Drawer
          location="left"
          size={200}
          hover
          collapsed={false}
          onStopHover={vi.fn()}
        >
          <div style={{ height: 300 }} />
        </Nav.Drawer>
      </div>,
      { wrapper },
    );
    const keys = container.querySelector(".lyra-shortcut__keys");
    const drawer = container.querySelector(".console-nav__drawer");
    assert(keys != null && drawer != null);
    const { top, right, height } = keys.getBoundingClientRect();
    // The key reaches past the bar, where the drawer could cover it.
    expect(right).toBeGreaterThan(drawer.getBoundingClientRect().left + 2);
    const shown = document.elementFromPoint(right - 2, top + height / 2);
    expect(keys.contains(shown)).toBe(true);
  });
});
