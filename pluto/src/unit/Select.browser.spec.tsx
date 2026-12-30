// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it, vi } from "vitest";
import { type Locator, userEvent } from "vitest/browser";
import type { RenderResult } from "vitest-browser-react";

import { Unit } from "@/unit";

const trigger = (c: RenderResult): Locator => c.getByRole("button", { name: /^Unit / });

const option = (c: RenderResult, name: string | RegExp): Locator =>
  c.getByRole("option", { name });

const renderSelect = async (props: Partial<Unit.SelectProps> = {}) => {
  const handleChange = vi.fn();
  const c = await renderThemed(
    <Unit.Select value="psi" sources={["psi"]} onChange={handleChange} {...props} />,
  );
  return { c, handleChange };
};

describe("Unit.Select", () => {
  it("should call onChange with the symbol of the picked unit", async () => {
    const { c, handleChange } = await renderSelect();
    await userEvent.click(trigger(c));
    await userEvent.click(option(c, /^bar/));
    expect(handleChange.mock.calls[0][0]).toBe("bar");
  });

  it("should offer no unit that the numbers do not convert to", async () => {
    const { c } = await renderSelect();
    await userEvent.click(trigger(c));
    await expect.element(option(c, /^kPa/)).toBeVisible();
    expect(option(c, /^°C/).query()).toBeNull();
  });

  it("should find a unit by its name", async () => {
    const { c } = await renderSelect();
    await userEvent.click(trigger(c));
    await userEvent.keyboard("kilopascal");
    await expect.element(option(c, /^kPa/)).toBeVisible();
    await expect.poll(() => option(c, /^bar/).query()).toBeNull();
  });

  it("should show the unit of the numbers on Auto", async () => {
    const { c } = await renderSelect({ value: "", auto: "psi" });
    await expect.element(trigger(c)).toHaveTextContent("psiAuto");
  });

  it("should show No unit on Auto for numbers with no unit", async () => {
    const { c } = await renderSelect({ value: "", auto: "", sources: [""] });
    await expect.element(trigger(c)).toHaveTextContent("No unitAuto");
  });

  it("should call onChange with empty text for Auto", async () => {
    const { c, handleChange } = await renderSelect({ value: "bar", auto: "psi" });
    await userEvent.click(trigger(c));
    await userEvent.click(option(c, /Auto/));
    expect(handleChange.mock.calls[0][0]).toBe("");
  });

  it("should offer no Auto when it is absent", async () => {
    const { c } = await renderSelect();
    await userEvent.click(trigger(c));
    await expect.element(option(c, /^bar/)).toBeVisible();
    expect(option(c, /Auto/).query()).toBeNull();
  });

  it("should keep text that names no unit", async () => {
    const { c } = await renderSelect({ value: "widgets", sources: ["widgets"] });
    await expect.element(trigger(c)).toHaveTextContent("widgets");
  });

  it("should take the font and the color of the text around it inline", async () => {
    const c = await renderThemed(
      <div style={{ font: "italic 21px serif", color: "rgb(1, 2, 3)" }}>
        <Unit.Select value="psi" sources={["psi"]} onChange={() => {}} inline />
      </div>,
    );
    const { fontSize, fontStyle, color } = getComputedStyle(trigger(c).element());
    expect({ fontSize, fontStyle, color }).toEqual({
      fontSize: "21px",
      fontStyle: "italic",
      color: "rgb(1, 2, 3)",
    });
  });
});
