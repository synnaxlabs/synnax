// Copyright 2027 Synnax Labs, Inc.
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

const renderPanel = async (snapshot: Core.Snapshot) => {
  await page.viewport(280, 600);
  return await renderThemed(
    <Native.Provider bridge={pretend(snapshot, { platform: "windows" })}>
      <Panel />
    </Native.Provider>,
  );
};

describe("Panel", () => {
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

  it.each([
    ["an update that waits", /^Cancel update/, "Waiting"],
    ["a stop", /^Stop Core/, "Interrupts 3 recordings"],
  ])("should put the note of %s under its name", async (_, name, note) => {
    const { getByRole } = await renderPanel(
      pretendSnapshot("running", {
        snapshot: { update: pretendUpdate({ to: "0.64.10", phase: "waiting" }) },
      }),
    );
    const item = getByRole("menuitem", { name });
    const box = item.element().getBoundingClientRect();
    const label = item.getByText(name).element();
    const text = item.getByText(note).element();
    const line = text.getBoundingClientRect();
    expect(text.scrollWidth).toBeLessThanOrEqual(text.clientWidth);
    expect(line.left).toBe(label.getBoundingClientRect().left);
    expect(line.bottom).toBeLessThan(box.bottom);
    const shield = item
      .getByLabelText("Needs an administrator")
      .element()
      .getBoundingClientRect();
    expect(shield.left).toBeGreaterThan(line.right);
    expect(shield.right).toBeLessThan(box.right);
    expect(shield.width).toBeCloseTo(shield.height, 0);
  });

  it("should give each shield one place and the color of the text", async () => {
    const { container } = await renderPanel(
      pretendSnapshot("running", {
        snapshot: { update: pretendUpdate({ to: "0.64.10", phase: "waiting" }) },
      }),
    );
    const shields = [
      ...container.querySelectorAll("[aria-label='Needs an administrator']"),
    ];
    expect(shields.length).toBeGreaterThan(1);
    const ends = shields.map((shield) => shield.getBoundingClientRect().right);
    expect(new Set(ends).size).toBe(1);
    for (const shield of shields) {
      const item = shield.closest("[role=menuitem]");
      if (item == null) throw new Error("the shield is in no item");
      expect(getComputedStyle(shield).color).toBe(getComputedStyle(item).color);
    }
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

  it("should show the copy button of the address under the pointer", async () => {
    const { getByText, container } = await renderPanel(pretendSnapshot());
    const tools = container.querySelector(".manager-reveal__tools");
    if (tools == null) throw new Error("the address has no copy button");
    await getByText(/^Synnax Core/).hover();
    await expect.poll(() => getComputedStyle(tools).opacity).toBe("0");
    const address = getByText("test-cell-2:9090");
    const { left } = address.element().getBoundingClientRect();
    await address.hover();
    await expect.poll(() => getComputedStyle(tools).opacity).toBe("1");
    expect(address.element().getBoundingClientRect().left).toBe(left);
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
