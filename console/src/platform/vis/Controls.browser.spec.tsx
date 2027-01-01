// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { Vis } from "@/platform/vis";
import { renderWithConsole } from "@/testutil";

const opacities = (): string[] =>
  ["Outer", "Inner", "Pinned"].map(
    (name) => getComputedStyle(screen.getByText(name)).opacity,
  );

describe("Vis.Controls", () => {
  it("keeps only a pinned control in view when the pointer leaves the tab", async () => {
    await renderWithConsole(
      <>
        <div className="lyra-tabs__content" style={{ height: 200 }}>
          <Vis.Controls x>
            <button>Outer</button>
            <div>
              <button>Inner</button>
              <button className={Vis.CONTROLS_PINNED_CLASS}>Pinned</button>
            </div>
          </Vis.Controls>
        </div>
        <button>Outside</button>
      </>,
    );
    await userEvent.hover(screen.getByText("Pinned"));
    await expect.poll(opacities).toEqual(["1", "1", "1"]);
    await userEvent.hover(screen.getByText("Outside"));
    await expect.poll(opacities).toEqual(["0", "0", "1"]);
  });

  it("keeps every control in view while one has the keyboard focus", async () => {
    await renderWithConsole(
      <>
        <button>Outside</button>
        <div className="lyra-tabs__content" style={{ height: 200 }}>
          <Vis.Controls x>
            <button>Outer</button>
            <input aria-label="Field" />
            <div>
              <button>Inner</button>
              <button className={Vis.CONTROLS_PINNED_CLASS}>Pinned</button>
            </div>
          </Vis.Controls>
        </div>
      </>,
    );
    await userEvent.click(screen.getByText("Outside"));
    await expect.poll(opacities).toEqual(["0", "0", "1"]);
    act(() => screen.getByLabelText("Field").focus());
    await expect.poll(opacities).toEqual(["1", "1", "1"]);
  });

  it("wraps its buttons to stay inside a narrow pane", async () => {
    const names = ["First", "Second", "Third", "Fourth"];
    await renderWithConsole(
      <div className="lyra-tabs__content" style={{ width: 140, height: 200 }}>
        <Vis.Controls x>
          {names.map((name) => (
            <button key={name} style={{ width: 60, flexShrink: 0 }}>
              {name}
            </button>
          ))}
        </Vis.Controls>
      </div>,
    );
    const pane = screen.getByRole("toolbar").parentElement?.getBoundingClientRect();
    if (pane == null) throw new Error("the controls have no pane");
    const buttons = names.map((name) => screen.getByText(name).getBoundingClientRect());
    buttons.forEach(({ left, right }) => {
      expect(left).toBeGreaterThanOrEqual(pane.left);
      expect(right).toBeLessThanOrEqual(pane.right);
    });
    // Each line ends at the same edge, so the last button keeps its place.
    expect(buttons[3].right).toBe(buttons[0].right);
    expect(buttons[3].top).toBeGreaterThan(buttons[0].top);
  });
});
