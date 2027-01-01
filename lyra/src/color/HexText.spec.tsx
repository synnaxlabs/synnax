// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Color } from "@/color";
import { CSS } from "@/css";

const renderHexText = (props: Partial<Color.HexTextProps> = {}): RenderResult =>
  render(
    <Color.HexText
      aria-label="Color"
      text="ff0000"
      alpha={1}
      onChange={vi.fn()}
      {...props}
    />,
  );

const textOf = (c: RenderResult): HTMLInputElement =>
  c.getByLabelText("Color") as HTMLInputElement;

const boxOf = (c: RenderResult): Element | null =>
  textOf(c).closest(`.${CSS.B("color-hex-text")}`);

describe("HexText", () => {
  it("should mark a name until the user types", () => {
    const c = renderHexText({ text: "Fault", named: true });
    expect(boxOf(c)?.className).toContain(CSS.M("named"));
    fireEvent.change(textOf(c), { target: { value: "0f0" } });
    expect(boxOf(c)?.className).not.toContain(CSS.M("named"));
  });

  it("should not mark hex digits", () => {
    const c = renderHexText();
    expect(boxOf(c)?.className).not.toContain(CSS.M("named"));
  });

  it("should discard a short hex when the user presses Escape", () => {
    const onChange = vi.fn();
    const c = renderHexText({ onChange });
    act(() => textOf(c).focus());
    fireEvent.change(textOf(c), { target: { value: "0f0" } });
    fireEvent.keyDown(textOf(c), { key: "Escape" });
    expect(onChange).not.toHaveBeenCalled();
    expect(textOf(c).value).toEqual("ff0000");
  });

  it("should discard a complete hex on Escape when it applies on blur", () => {
    const onChange = vi.fn();
    const c = renderHexText({ onChange, onlyChangeOnBlur: true });
    act(() => textOf(c).focus());
    fireEvent.change(textOf(c), { target: { value: "00ff00" } });
    fireEvent.keyDown(textOf(c), { key: "Escape" });
    expect(onChange).not.toHaveBeenCalled();
    expect(textOf(c).value).toEqual("ff0000");
  });

  it("should put a name back when the user presses Escape", () => {
    const onChange = vi.fn();
    const c = renderHexText({ text: "Fault", named: true, onChange });
    act(() => textOf(c).focus());
    fireEvent.change(textOf(c), { target: { value: "0f0" } });
    fireEvent.keyDown(textOf(c), { key: "Escape" });
    expect(onChange).not.toHaveBeenCalled();
    expect(textOf(c).value).toEqual("Fault");
    expect(boxOf(c)?.className).toContain(CSS.M("named"));
  });

  it("should keep the alpha of a pasted color when it applies on Enter", () => {
    const onChange = vi.fn();
    const c = renderHexText({ onChange, alpha: 0.5, onlyChangeOnBlur: true });
    fireEvent.paste(textOf(c), {
      clipboardData: { getData: () => "rgb(0, 0, 255)" },
    });
    fireEvent.keyDown(textOf(c), { key: "Enter" });
    expect(onChange).toHaveBeenCalledOnce();
    expect(color.hex(mustAt(onChange.mock.calls, 0)[0])).toEqual("#0000ff");
  });

  it("should keep a held opaque paste opaque when alpha changes before Enter", () => {
    const onChange = vi.fn();
    const props = { onChange, onlyChangeOnBlur: true, alpha: 1 };
    const c = renderHexText(props);
    fireEvent.paste(textOf(c), {
      clipboardData: { getData: () => "rgb(0, 0, 255)" },
    });
    c.rerender(
      <Color.HexText aria-label="Color" text="ff0000" {...props} alpha={0.5} />,
    );
    fireEvent.keyDown(textOf(c), { key: "Enter" });
    expect(onChange).toHaveBeenCalledOnce();
    expect(color.hex(mustAt(onChange.mock.calls, 0)[0])).toEqual("#0000ff");
  });

  it("should commit typed text, not a held paste, after the user types", () => {
    const onChange = vi.fn();
    const c = renderHexText({ onChange, onlyChangeOnBlur: true });
    act(() => textOf(c).focus());
    fireEvent.paste(textOf(c), {
      clipboardData: { getData: () => "rgb(0, 0, 255)" },
    });
    fireEvent.change(textOf(c), { target: { value: "00ff00" } });
    fireEvent.blur(textOf(c));
    expect(onChange).toHaveBeenCalledOnce();
    expect(color.hex(mustAt(onChange.mock.calls, 0)[0])).toEqual("#00ff00");
  });

  it("should discard a held paste on Escape", () => {
    const onChange = vi.fn();
    const c = renderHexText({ onChange, onlyChangeOnBlur: true });
    act(() => textOf(c).focus());
    fireEvent.paste(textOf(c), {
      clipboardData: { getData: () => "rgb(0, 0, 255)" },
    });
    fireEvent.keyDown(textOf(c), { key: "Escape" });
    fireEvent.blur(textOf(c));
    expect(onChange).not.toHaveBeenCalled();
    expect(textOf(c).value).toEqual("ff0000");
  });
});
