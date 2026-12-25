// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { CSSProperties } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";

import { computed, renderThemed, resolve } from "@/styletest";
import { Window } from "@/window";

const BAR: CSSProperties = {
  position: "absolute",
  top: 50,
  left: 50,
  display: "flex",
  height: 42,
};

// The two properties that the component documents for its host.
const REACH = {
  "--pluto-window-buttons-reach-top": "20px",
  "--pluto-window-buttons-reach-right": "12px",
} as CSSProperties;

const buttonAt = (x: number, y: number): string | null =>
  document.elementFromPoint(x, y)?.closest("button")?.getAttribute("aria-label") ??
  null;

const renderButtons = async (style?: CSSProperties) => {
  const { getByRole } = await renderThemed(
    <div style={{ ...BAR, ...style }}>
      <Window.Buttons />
    </div>,
  );
  return {
    close: getByRole("button", { name: "Close" }).element(),
    minimize: getByRole("button", { name: "Minimize" }).element(),
  };
};

describe("Window.Buttons", () => {
  it("should click over the full height of the bar", async () => {
    const { minimize } = await renderButtons();
    const { left, width, top, height } = minimize.getBoundingClientRect();
    expect(height).toBe(BAR.height);
    expect(buttonAt(left + width / 2, top + 1)).toBe("Minimize");
    expect(buttonAt(left + width / 2, top - 1)).toBeNull();
  });

  it("should reach the edges that the host sets", async () => {
    const { close, minimize } = await renderButtons(REACH);
    const corner = close.getBoundingClientRect();
    expect(buttonAt(corner.right + 11, corner.top - 19)).toBe("Close");
    expect(buttonAt(corner.right + 13, corner.top)).toBeNull();
    const { left, width, top } = minimize.getBoundingClientRect();
    expect(buttonAt(left + width / 2, top - 19)).toBe("Minimize");
  });

  it("should turn only close red on hover", async () => {
    const { close, minimize } = await renderButtons();
    await userEvent.hover(minimize);
    expect(getComputedStyle(minimize, "::before").backgroundColor).toBe(
      resolve("var(--pluto-fill-hover)", "background-color"),
    );
    await userEvent.hover(close);
    expect(computed(close, "color")).toBe(resolve("var(--pluto-white)"));
    expect(getComputedStyle(close, "::before").backgroundColor).toBe(
      resolve("var(--pluto-error-m1)", "background-color"),
    );
    // Only the pill fills, so no square frame shows around it.
    expect(computed(close, "background-color")).toBe(
      resolve("transparent", "background-color"),
    );
  });
});
