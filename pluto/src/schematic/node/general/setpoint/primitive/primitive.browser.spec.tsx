// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { box } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import type { ComponentProps, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Primitive as Base } from "@/schematic/node/common/primitive";
import { Primitive } from "@/schematic/node/general/setpoint/primitive";
import { Command } from "@/vis/command";

interface FieldProps extends Omit<
  ComponentProps<typeof Primitive.Setpoint>,
  "draft" | "onSend"
> {
  /** What the command channel holds. */
  asked?: number;
}

const Setpoint = ({ asked = 70, ...props }: FieldProps): ReactElement => (
  <Primitive.Setpoint
    size="medium"
    inlineSize={100}
    {...props}
    draft={Command.useDraft<number>(asked)}
    onSend={() => {}}
    readback={<Base.Readout size="medium" value="69.8" agrees />}
  />
);

const setup = async (props: FieldProps = {}) => {
  const { container, getByRole, getByText, rerender } = await renderThemed(
    <Setpoint {...props} />,
  );
  const find = (selector: string): HTMLElement => {
    const el = container.querySelector<HTMLElement>(selector);
    if (el == null) throw new Error(`expected ${selector}`);
    return el;
  };
  const input = getByRole("textbox").element();
  return {
    root: find(".pluto-command-field"),
    control: find(".pluto-command-field__control"),
    readout: find(".pluto-symbol-readout-tray"),
    input,
    find,
    button: (name: string) => getByRole("button", { name }).element(),
    text: (value: string) => getByText(value, { exact: true }),
    update: async (next: FieldProps) => await rerender(<Setpoint {...next} />),
    type: (value: string) => fireEvent.input(input, { target: { value } }),
  };
};

describe("setpoint symbol", () => {
  it("should stack what the device reports under what was asked", async () => {
    const { control, readout, input, text } = await setup();
    expect(readout.getBoundingClientRect().top).toBeCloseTo(
      control.getBoundingClientRect().bottom,
      0,
    );
    expect(readout.offsetWidth).toBe(control.offsetWidth);
    const reported = text("69.8").element();
    expect(parseFloat(getComputedStyle(reported).fontSize)).toBeLessThan(
      parseFloat(getComputedStyle(input).fontSize),
    );
    const start =
      input.getBoundingClientRect().left +
      parseFloat(getComputedStyle(input).paddingLeft);
    expect(reported.getBoundingClientRect().left).toBeCloseTo(start, 0);
  });

  it("should put the check right after the value, in gray", async () => {
    const { text, find } = await setup();
    const check = find(".pluto-symbol-readout-tray__check");
    const gap =
      check.getBoundingClientRect().left -
      text("69.8").element().getBoundingClientRect().right;
    expect(gap).toBeGreaterThan(0);
    expect(gap).toBeLessThan(10);
    expect(getComputedStyle(check).color).toBe(resolve("var(--pluto-gray-l8)"));
  });

  it("should draw every line in the color that a person picks", async () => {
    const { control, readout, button } = await setup({
      fillColor: "#ffaa00",
      step: 5,
    });
    const line = getComputedStyle(control).borderTopColor;
    expect(line).not.toBe(resolve("var(--pluto-gray-l6)"));
    for (const el of [readout, button("Increase by 5"), button("Decrease by 5")])
      expect(getComputedStyle(el).borderBottomColor).toBe(line);
    expect(getComputedStyle(readout).backgroundColor).not.toBe(
      resolve("var(--pluto-gray-l0)"),
    );
  });

  it("should join steps to both sides, as tall as both values", async () => {
    const { control, readout, button } = await setup({ step: 5 });
    const [less, more, field] = [
      button("Decrease by 5"),
      button("Increase by 5"),
      control,
    ].map((el) => box.construct(el));
    // Two joined parts share one line.
    expect(box.right(less) - box.left(field)).toBeCloseTo(1, 0);
    expect(box.right(field) - box.left(more)).toBeCloseTo(1, 0);
    for (const step of [less, more]) {
      expect(box.top(step)).toBeCloseTo(box.top(field), 0);
      expect(box.bottom(step)).toBeCloseTo(box.bottom(box.construct(readout)), 0);
    }
  });

  it("should hold its width while a person types", async () => {
    const { root, type, text } = await setup();
    const { offsetWidth } = root;
    expect(text("Set").query()).toBeNull();
    type("75");
    await expect.element(text("Set")).toBeInTheDocument();
    expect(root.offsetWidth).toBe(offsetWidth);
  });

  it("should grow a narrow field while a person types, and then shrink it", async () => {
    const { root, input, type, text, update } = await setup({ inlineSize: 50 });
    expect(root.offsetWidth).toBe(50);
    type("75");
    await expect.element(text("Set")).toBeInTheDocument();
    expect(root.offsetWidth).toBeGreaterThan(50);
    expect(input.getBoundingClientRect().width).toBeGreaterThan(30);
    fireEvent.blur(input);
    fireEvent.click(text("Set").element());
    await update({ inlineSize: 50, asked: 75 });
    await expect.element(text("Set")).not.toBeInTheDocument();
    expect(root.offsetWidth).toBe(50);
  });

  it("should keep the size of a field that has room for its number and Set", async () => {
    const { root, type, text } = await setup({ asked: 2650 });
    const { offsetWidth } = root;
    type("2700");
    await expect.element(text("Set")).toBeInTheDocument();
    expect(root.offsetWidth).toBe(offsetWidth);
  });

  it.each([2650, 1000.25, -12345, 1234567890])(
    "should grow a narrow field until it shows %d whole beside Set",
    async (asked) => {
      const { input, button, text } = await setup({ inlineSize: 50, step: 50, asked });
      fireEvent.click(button("Increase by 50"));
      await expect.element(text("Set")).toBeInTheDocument();
      expect(input).toHaveProperty("value", (asked + 50).toString());
      expect(input.scrollWidth).toBeLessThanOrEqual(input.clientWidth);
    },
  );
});
