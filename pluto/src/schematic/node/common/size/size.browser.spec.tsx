// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { Text } from "@synnaxlabs/lyra/text";
import { fireEvent } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Button } from "@/schematic/node/general/button";
import { Input } from "@/schematic/node/general/input";
import { Primitive as InputPrimitive } from "@/schematic/node/general/input/primitive";
import { Select } from "@/schematic/node/general/select";
import { Primitive as SelectPrimitive } from "@/schematic/node/general/select/primitive";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { Primitive as SetpointPrimitive } from "@/schematic/node/general/setpoint/primitive";
import { Command } from "@/vis/command";

interface SymbolProps {
  size: Component.Size;
}

const SYMBOLS: Record<string, (props: SymbolProps) => ReactElement> = {
  button: (props) => (
    <Button.spec.Preview
      {...schematic.buttonNodeConfigZ.parse({
        ...props,
        variant: "button",
        label: { text: "Text" },
      })}
    />
  ),
  input: (props) => (
    <Input.spec.Preview
      {...schematic.inputNodeConfigZ.parse({ ...props, variant: "input" })}
    />
  ),
  select: (props) => (
    <Select.spec.Preview
      {...schematic.selectNodeConfigZ.parse({ ...props, variant: "select" })}
    />
  ),
  setpoint: (props) => (
    <Setpoint.spec.Preview
      {...schematic.setpointNodeConfigZ.parse({ ...props, variant: "setpoint" })}
    />
  ),
};

const InputField = (): ReactElement => (
  <InputPrimitive.Input draft={Command.useDraft("1")} />
);

const SetpointField = (): ReactElement => (
  <SetpointPrimitive.Setpoint draft={Command.useDraft<number>(1)} onSend={() => {}} />
);

const SelectField = (): ReactElement => (
  <SelectPrimitive.Select
    draft={Command.useDraft("a")}
    options={[
      { key: "a", name: "A", value: 1 },
      { key: "b", name: "B", value: 2 },
    ]}
    onSend={() => {}}
  />
);

const FIELD_SELECTORS: Record<string, string> = {
  button: ".lyra-btn",
  input: "input",
  select: ".lyra-btn",
  setpoint: "input",
};

const fontSize = (el: Element): number => parseFloat(getComputedStyle(el).fontSize);

const measure = async (symbol: string, props: SymbolProps): Promise<number[]> => {
  const { container } = await renderThemed(SYMBOLS[symbol](props));
  const field = container.querySelector(FIELD_SELECTORS[symbol]);
  if (field == null) throw new Error(`expected a ${symbol} field`);
  if (symbol === "button") return [fontSize(field)];
  const send = [...container.querySelectorAll("button")].find(
    (b) => b.textContent === "Set",
  );
  if (send == null) throw new Error(`expected a ${symbol} send button`);
  return [fontSize(field), fontSize(send)];
};

const STANDARD_PX: [Component.Size, number][] = [
  ["tiny", 12],
  ["small", 14],
  ["medium", 16],
  ["large", 21],
  ["huge", 27],
];

describe("symbol text scale", () => {
  describe.each(Object.keys(SYMBOLS))("%s", (symbol) => {
    it.each(STANDARD_PX)("should render %s text at %i px", async (size, px) => {
      const sizes = await measure(symbol, { size });
      for (const measured of sizes) expect(measured).toBeCloseTo(px, 0);
    });
  });

  it.each(STANDARD_PX)("should render a %s label at %i px", async (size, px) => {
    const { getByText } = await renderThemed(
      <Text.Text level={nodeSize.LEVELS[size]}>Label</Text.Text>,
    );
    expect(fontSize(getByText("Label").element())).toBeCloseTo(px, 0);
  });

  describe("Set button", () => {
    const expectDivider = (container: HTMLElement): void => {
      const send = [...container.querySelectorAll("button")].find(
        (b) => b.textContent === "Set",
      );
      const field = container.querySelector(".pluto-command-field__control");
      if (send == null || field == null) throw new Error("expected a field with Set");
      const control = getComputedStyle(field);
      const button = getComputedStyle(send);
      const outer = parseFloat(control.borderTopWidth);
      expect(outer).toBeGreaterThan(0);
      expect(parseFloat(control.borderRightWidth)).toBe(outer);
      expect(parseFloat(button.borderLeftWidth)).toBe(0);
      expect(parseFloat(button.borderRightWidth)).toBe(outer);
      expect(send.getBoundingClientRect().left).toBeCloseTo(
        field.getBoundingClientRect().right,
        0,
      );
    };

    it.each(["input", "setpoint", "select"])(
      "should draw one divider in the disabled %s preview",
      async (symbol) => {
        const { container } = await renderThemed(SYMBOLS[symbol]({ size: "medium" }));
        expectDivider(container);
      },
    );

    it.each([
      ["input", InputField],
      ["setpoint", SetpointField],
      ["select", SelectField],
    ] as const)(
      "should join the %s with a single divider once it holds an edit",
      async (_, EditedField) => {
        const { container, getByText } = await renderThemed(<EditedField />);
        expect(getByText("Set").query()).toBeNull();
        const input = container.querySelector("input");
        if (input != null) fireEvent.input(input, { target: { value: "5" } });
        else {
          fireEvent.click(getByText("A", { exact: true }).element());
          const option = getByText("B", { exact: true });
          await expect.element(option).toBeInTheDocument();
          fireEvent.click(option.element());
        }
        expect(container.querySelector(".pluto--dirty")).not.toBeNull();
        expectDivider(container);
      },
    );
  });

  describe("readout", () => {
    it.each(Component.SIZES)("should fit %s text inside the readout", async (size) => {
      const { container } = await renderThemed(
        <Primitive.Readout size={size} value="100.0" />,
      );
      const readout = container.querySelector<HTMLElement>(
        ".pluto-symbol-readout-tray",
      );
      const value = readout?.querySelector("p, h3, h4, small");
      if (readout == null || value == null) throw new Error("expected a readout");
      const outer = readout.getBoundingClientRect();
      const inner = value.getBoundingClientRect();
      expect(inner.top).toBeGreaterThanOrEqual(outer.top);
      expect(inner.bottom).toBeLessThanOrEqual(outer.bottom);
    });
  });
});
