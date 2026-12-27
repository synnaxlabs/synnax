// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend, pretendSnapshot, pretendUpdate } from "@/native/testutil";
import { Panel } from "@/panel";

const renderPanel = async (
  snapshot: Core.Snapshot,
  overrides?: Partial<Native.Bridge>,
) => {
  await page.viewport(280, 600);
  return await renderThemed(
    <Native.Provider bridge={pretend(snapshot, overrides)}>
      <Panel />
    </Native.Provider>,
  );
};

describe("Panel", () => {
  it.each([
    ["draw its border and corners on macOS", "macos", true],
    ["leave its border and corners to Windows", "windows", false],
  ] as const)("should %s", async (_, platform, draws) => {
    const { getByRole } = await renderPanel(pretendSnapshot(), { platform });
    const style = getComputedStyle(getByRole("menu").element());
    expect(parseFloat(style.borderTopWidth) > 0).toBe(draws);
    expect(parseFloat(style.borderTopLeftRadius) > 0).toBe(draws);
  });

  it("should cut a long error at one line", async () => {
    const failWith = (message: string): Core.Snapshot =>
      pretendSnapshot("failed", { state: { cause: { type: "other", message } } });
    const short = await renderPanel(failWith("raw"));
    const { height } = short.getByRole("menu").element().getBoundingClientRect();
    await short.unmount();
    const long = "Failed to open the engine ".repeat(20).trim();
    const { getByRole, getByText } = await renderPanel(failWith(long));
    expect(getByRole("menu").element().getBoundingClientRect().height).toBe(height);
    const line = getByText(long).element().getBoundingClientRect();
    expect(line.right).toBeLessThan(window.innerWidth);
  });

  it("should keep the lock of an update that waits inside the panel", async () => {
    const { getByRole, getByText } = await renderPanel(
      pretendSnapshot("running", {
        snapshot: { update: pretendUpdate({ to: "0.64.10", phase: "waiting" }) },
      }),
    );
    // The words at the end of another item end where this lock must end.
    const { right } = getByText("Core keeps running").element().getBoundingClientRect();
    const lock = getByRole("menuitem", { name: /^Cancel update/ })
      .getByLabelText("Needs an administrator")
      .element()
      .getBoundingClientRect();
    expect(lock.right).toBeCloseTo(right, 0);
    expect(lock.width).toBeCloseTo(lock.height, 0);
    const waiting = getByText("Waiting").element().getBoundingClientRect();
    expect(lock.left).toBeGreaterThan(waiting.right);
  });

  it("should show all of what to do about a full disk", async () => {
    const { getByRole, getByText } = await renderPanel(
      pretendSnapshot("running", { state: { diskFull: true } }),
    );
    const text = getByText(/^The disk that holds/).element();
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth);
    expect(text.scrollHeight).toBeLessThanOrEqual(text.clientHeight);
    const panel = getByRole("menu").element();
    expect(panel.scrollWidth).toBeLessThanOrEqual(panel.clientWidth);
  });

  it("should line up the recordings with its items", async () => {
    const { container } = await renderPanel(pretendSnapshot());
    const left = (selector: string): number => {
      const icon = container.querySelector(selector);
      if (icon == null) throw new Error(`no icon matches ${selector}`);
      return icon.getBoundingClientRect().left;
    };
    expect(left("li svg")).toBeCloseTo(left("button[role=menuitem] svg"), 0);
  });
});
