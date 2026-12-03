// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, expectTypeOf, it, type Mock, vi } from "vitest";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Shortcut } from "@/shortcut";
import { Theming } from "@/theming";
import { Triggers } from "@/triggers";

const RED = "#ff0000";
const GRAY = "#888888";

const FAULT: Color.Library = {
  palettes: [
    { key: "p", name: "Alarms", colors: [{ key: "fault", name: "Fault", light: RED }] },
  ],
  named: "fault",
  onNamedChange: vi.fn(),
};

const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
  <Shortcut.Provider>
    <Triggers.Provider>
      <Theming.Provider>{children}</Theming.Provider>
    </Triggers.Provider>
  </Shortcut.Provider>
);

const renderInput = (props: Partial<Color.InputProps> = {}): RenderResult =>
  render(
    <Color.Input aria-label="Color" fallback={GRAY} onChange={vi.fn()} {...props} />,
    { wrapper: Wrapper },
  );

const textOf = (c: RenderResult): HTMLInputElement =>
  c.getByLabelText("Color") as HTMLInputElement;

const lastValue = (onChange: Mock): color.Color | undefined =>
  onChange.mock.calls.at(-1)?.[0];

describe("Input", () => {
  it("should show the hex digits of a set value", () => {
    const c = renderInput({ value: RED });
    expect(textOf(c).value).toEqual("ff0000");
  });

  it("should show Auto and mark the swatch while the value is absent", () => {
    const c = renderInput();
    expect(textOf(c).value).toEqual("");
    expect(textOf(c).placeholder).toEqual("Auto");
    const swatch = c.container.querySelector(`.${CSS.B("color-swatch")}`);
    expect(swatch?.className).toContain(CSS.M("auto"));
  });

  it("should show Mixed and mark the swatch while mixed", () => {
    const c = renderInput({ value: RED, mixed: true });
    expect(textOf(c).value).toEqual("");
    expect(textOf(c).placeholder).toEqual("Mixed");
    const swatch = c.container.querySelector(`.${CSS.B("color-swatch")}`);
    expect(swatch?.className).toContain(CSS.M("mixed"));
  });

  describe("linked to a named color", () => {
    it("should show the name in the text font as the value of the box", () => {
      const c = renderInput({ value: RED, library: FAULT });
      expect(textOf(c).value).toEqual("Fault");
      expect(c.queryByText("#")).toBeNull();
      const box = textOf(c).closest(`.${CSS.B("color-hex-text")}`);
      expect(box?.className).toContain(CSS.M("named"));
    });

    it("should keep the link when the box blurs with no edit", () => {
      const onChange = vi.fn();
      const c = renderInput({ value: RED, library: FAULT, onChange });
      act(() => textOf(c).focus());
      act(() => textOf(c).blur());
      expect(onChange).not.toHaveBeenCalled();
      expect(textOf(c).value).toEqual("Fault");
    });

    it("should put the name back when the user presses Escape", () => {
      const onChange = vi.fn();
      const c = renderInput({ value: RED, library: FAULT, onChange });
      act(() => textOf(c).focus());
      fireEvent.change(textOf(c), { target: { value: "0f0" } });
      fireEvent.keyDown(textOf(c), { key: "Escape" });
      expect(onChange).not.toHaveBeenCalled();
      expect(textOf(c).value).toEqual("Fault");
    });

    it("should keep the link when the user commits a name that is also a color", () => {
      const coral: Color.Library = {
        ...FAULT,
        palettes: [
          {
            key: "p",
            name: "Alarms",
            colors: [{ key: "fault", name: "Coral", light: RED }],
          },
        ],
      };
      const onChange = vi.fn();
      const c = renderInput({ value: RED, library: coral, onChange });
      act(() => textOf(c).focus());
      fireEvent.change(textOf(c), { target: { value: "Cora" } });
      fireEvent.change(textOf(c), { target: { value: "Coral" } });
      fireEvent.keyDown(textOf(c), { key: "Enter" });
      expect(onChange).not.toHaveBeenCalled();
      expect(textOf(c).value).toEqual("Coral");
    });

    it("should take the link only from the library", () => {
      expectTypeOf<Color.InputProps>().not.toHaveProperty("named");
    });

    it("should unlink when the user types a hex", () => {
      const onChange = vi.fn();
      const c = renderInput({ value: RED, library: FAULT, onChange });
      fireEvent.change(textOf(c), { target: { value: "0000ff" } });
      expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
    });
  });

  it("should apply a typed hex while mixed", () => {
    const onChange = vi.fn();
    const c = renderInput({ mixed: true, onChange });
    fireEvent.change(textOf(c), { target: { value: "0000ff" } });
    expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
  });

  it("should apply a complete hex as the user types", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: RED, onChange });
    fireEvent.change(textOf(c), { target: { value: "0000ff" } });
    expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
  });

  it("should apply a short hex on Enter", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: RED, onChange });
    fireEvent.change(textOf(c), { target: { value: "0f0" } });
    expect(onChange).not.toHaveBeenCalled();
    fireEvent.keyDown(textOf(c), { key: "Enter" });
    expect(color.hex(lastValue(onChange))).toEqual("#00ff00");
  });

  it("should keep the alpha when the typed hex has none", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: "#ff000080", onChange });
    fireEvent.change(textOf(c), { target: { value: "0000ff" } });
    expect(color.opacity(lastValue(onChange) ?? color.TRANSPARENT)).toBeCloseTo(0.5, 2);
  });

  it("should make a typed hex opaque from Auto on a clear fallback", () => {
    const onChange = vi.fn();
    const c = renderInput({ fallback: color.TRANSPARENT, onChange });
    fireEvent.change(textOf(c), { target: { value: "0000ff" } });
    expect(color.opacity(lastValue(onChange) ?? color.TRANSPARENT)).toEqual(1);
  });

  it("should apply a pasted CSS color at once", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: RED, onChange });
    fireEvent.paste(textOf(c), {
      clipboardData: { getData: () => "rgb(0, 0, 255)" },
    });
    expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
  });

  it("should clear the value when the user empties the box", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: RED, onChange });
    fireEvent.change(textOf(c), { target: { value: "" } });
    fireEvent.blur(textOf(c));
    expect(onChange).toHaveBeenCalledWith(undefined);
  });

  it("should revert text that is not a color", () => {
    const onChange = vi.fn();
    const c = renderInput({ value: RED, onChange });
    fireEvent.change(textOf(c), { target: { value: "zzz" } });
    fireEvent.blur(textOf(c));
    expect(onChange).not.toHaveBeenCalled();
    expect(textOf(c).value).toEqual("ff0000");
  });

  describe("onlyChangeOnBlur", () => {
    it("should hold a typed hex until blur", () => {
      const onChange = vi.fn();
      const c = renderInput({ value: RED, onChange, onlyChangeOnBlur: true });
      fireEvent.change(textOf(c), { target: { value: "0000ff" } });
      expect(onChange).not.toHaveBeenCalled();
      fireEvent.blur(textOf(c));
      expect(onChange).toHaveBeenCalledOnce();
      expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
    });

    it("should hold a paste until Enter", () => {
      const onChange = vi.fn();
      const c = renderInput({ value: RED, onChange, onlyChangeOnBlur: true });
      fireEvent.paste(textOf(c), {
        clipboardData: { getData: () => "rgb(0, 0, 255)" },
      });
      expect(onChange).not.toHaveBeenCalled();
      expect(textOf(c).value).toEqual("0000ff");
      fireEvent.keyDown(textOf(c), { key: "Enter" });
      expect(color.hex(lastValue(onChange))).toEqual("#0000ff");
    });
  });
});
