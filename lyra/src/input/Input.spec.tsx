// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  fireEvent,
  render,
  type RenderResult,
  screen,
} from "@testing-library/react";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { Input } from "@/input";
import { preloadMath, settleMath } from "@/testutil";

describe("Input", () => {
  describe("Text", () => {
    describe("Basic Rendering", () => {
      it("should render a text input with the provided value", () => {
        const c = render(<Input.Text value="Hello" onChange={vi.fn()} />);
        const input = c.getByRole("textbox");
        expect(input).toBeTruthy();
        expect(input.tagName).toBe("INPUT");
        expect((input as HTMLInputElement).value).toBe("Hello");
      });

      it("should render with medium size by default", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--height-medium");
      });
    });

    describe("size", () => {
      it.each(["small", "large", "huge", "tiny"] as const)(
        "should render the height of the %s size",
        (size) => {
          const c = render(<Input.Text size={size} value="" onChange={vi.fn()} />);
          const container = c.getByRole("textbox").parentElement;
          expect(container?.className).toContain(`lyra--height-${size}`);
        },
      );
    });

    describe("variant", () => {
      it("should render an outlined input by default", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra-btn--outlined");
      });

      it("should render a text variant input", () => {
        const c = render(<Input.Text variant="text" value="" onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra-btn--text");
      });
    });

    describe("disabled", () => {
      it("should add the disabled class when disabled is true", () => {
        const c = render(<Input.Text disabled value="" onChange={vi.fn()} />);
        const input = c.getByRole("textbox");
        const container = input.parentElement;
        expect(container?.className).toContain("lyra--disabled");
        expect((input as HTMLInputElement).disabled).toBe(true);
      });

      it("should not call onChange when disabled", () => {
        const onChange = vi.fn();
        const c = render(<Input.Text disabled value="" onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "test" } });
        expect(onChange).not.toHaveBeenCalled();
      });
    });

    describe("onChange behavior", () => {
      it("should call onChange when input value changes", () => {
        const onChange = vi.fn();
        const c = render(<Input.Text value="" onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "test" } });
        expect(onChange).toHaveBeenCalledWith("test");
      });

      it("should not call onChange immediately when onlyChangeOnBlur is true", () => {
        const onChange = vi.fn();
        const c = render(<Input.Text value="" onChange={onChange} onlyChangeOnBlur />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "test" } });
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should call onChange on blur when onlyChangeOnBlur is true", () => {
        const onChange = vi.fn();
        const c = render(<Input.Text value="" onChange={onChange} onlyChangeOnBlur />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "test" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith("test");
      });

      it("should add a line on Enter and commit on Mod+Enter in an area", () => {
        const onChange = vi.fn();
        render(<Input.Text area value="" onChange={onChange} onlyChangeOnBlur />);
        const input = screen.getByRole<HTMLTextAreaElement>("textbox");
        act(() => input.focus());
        fireEvent.change(input, { target: { value: "one" } });
        // The browser adds the line, since nothing prevents the key.
        expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(true);
        expect(document.activeElement).toBe(input);
        expect(onChange).not.toHaveBeenCalled();
        fireEvent.change(input, { target: { value: "one\ntwo" } });
        fireEvent.keyDown(input, { key: "Enter", metaKey: true });
        expect(document.activeElement).not.toBe(input);
        expect(onChange).toHaveBeenCalledExactlyOnceWith("one\ntwo");
      });

      it("should discard typed text on Esc and show the stored value", () => {
        const onChange = vi.fn();
        render(<Input.Text value="stored" onChange={onChange} onlyChangeOnBlur />);
        const input = screen.getByRole<HTMLInputElement>("textbox");
        act(() => input.focus());
        fireEvent.change(input, { target: { value: "typed" } });
        fireEvent.keyDown(input, { key: "Escape" });
        expect(document.activeElement).not.toBe(input);
        expect(input.value).toBe("stored");
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should commit text typed after an Esc that keeps focus", () => {
        const onChange = vi.fn();
        render(
          <Input.Text
            value="stored"
            onChange={onChange}
            onlyChangeOnBlur
            onKeyDown={(e) => e.preventDefault()}
          />,
        );
        const input = screen.getByRole<HTMLInputElement>("textbox");
        act(() => input.focus());
        fireEvent.change(input, { target: { value: "typed" } });
        fireEvent.keyDown(input, { key: "Escape" });
        expect(document.activeElement).toBe(input);
        expect(input.value).toBe("stored");
        fireEvent.change(input, { target: { value: "again" } });
        act(() => input.blur());
        expect(onChange).toHaveBeenCalledExactlyOnceWith("again");
      });

      it("should not call onChange on a blur that leaves the text as it was", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Text value="original" onChange={onChange} onlyChangeOnBlur />,
        );
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.blur(input);
        fireEvent.focus(input);
        fireEvent.change(input, { target: { value: "new" } });
        fireEvent.change(input, { target: { value: "original" } });
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
      });
      it("should not write the focus value back over a change made while focused", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Text value="original" onChange={onChange} onlyChangeOnBlur />,
        );
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        c.rerender(<Input.Text value="remote" onChange={onChange} onlyChangeOnBlur />);
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
      });
    });

    describe("focus and blur handlers", () => {
      it("should call onFocus when input is focused", () => {
        const onFocus = vi.fn();
        const c = render(<Input.Text value="" onChange={vi.fn()} onFocus={onFocus} />);
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        expect(onFocus).toHaveBeenCalled();
      });

      it("should call onBlur when input loses focus", () => {
        const onBlur = vi.fn();
        const c = render(<Input.Text value="" onChange={vi.fn()} onBlur={onBlur} />);
        const input = c.getByRole("textbox");
        fireEvent.blur(input);
        expect(onBlur).toHaveBeenCalled();
      });
    });

    describe("selectOnFocus", () => {
      it("should select the value of an input that focuses itself on mount", () => {
        render(
          <Input.Text value="Field 5" onChange={vi.fn()} autoFocus selectOnFocus />,
        );
        const input = screen.getByRole<HTMLInputElement>("textbox");
        expect(document.activeElement).toBe(input);
        expect([input.selectionStart, input.selectionEnd]).toEqual([0, 7]);
      });

      it("should not select the value of an input without selectOnFocus", () => {
        render(<Input.Text value="Field 5" onChange={vi.fn()} autoFocus />);
        const input = screen.getByRole<HTMLInputElement>("textbox");
        expect(document.activeElement).toBe(input);
        expect(input.selectionStart).toBe(input.selectionEnd);
      });
    });

    describe("resetOnBlurIfEmpty", () => {
      it("should reset to the original value with no onChange on blur if empty", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Text
            value="original"
            onChange={onChange}
            resetOnBlurIfEmpty
            onlyChangeOnBlur
          />,
        );
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.change(input, { target: { value: "" } });
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
        expect(input).toHaveProperty("value", "original");
      });

      it("should reset to the original value on blur if it holds only spaces", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Text
            value="original"
            onChange={onChange}
            resetOnBlurIfEmpty
            onlyChangeOnBlur
          />,
        );
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.change(input, { target: { value: "   " } });
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
        expect(input).toHaveProperty("value", "original");
      });

      it("should not write the focus value over a change made while focused when emptied", () => {
        const onChange = vi.fn();
        const props = { onChange, resetOnBlurIfEmpty: true, onlyChangeOnBlur: true };
        const c = render(<Input.Text value="original" {...props} />);
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        c.rerender(<Input.Text value="remote" {...props} />);
        fireEvent.change(input, { target: { value: "" } });
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should change an emptied value back to the original on blur", () => {
        const onChange = vi.fn();
        const Controlled = () => {
          const [value, setValue] = useState("original");
          return (
            <Input.Text
              value={value}
              onChange={(next) => {
                onChange(next);
                setValue(next);
              }}
              resetOnBlurIfEmpty
            />
          );
        };
        const c = render(<Controlled />);
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.change(input, { target: { value: "" } });
        fireEvent.blur(input);
        expect(onChange.mock.calls).toEqual([[""], ["original"]]);
        expect(input).toHaveProperty("value", "original");
      });

      it("should not reset if input is not empty on blur", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Text value="original" onChange={onChange} resetOnBlurIfEmpty />,
        );
        const input = c.getByRole("textbox");
        fireEvent.focus(input);
        fireEvent.change(input, { target: { value: "new" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith("new");
      });
    });

    describe("placeholder", () => {
      it("should render a string placeholder", () => {
        const c = render(
          <Input.Text value="" onChange={vi.fn()} placeholder="Enter text" />,
        );
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.placeholder).toBe("Enter text");
      });

      it("should render a React node placeholder when value is empty", () => {
        const c = render(
          <Input.Text
            value=""
            onChange={vi.fn()}
            placeholder={<span>Custom placeholder</span>}
          />,
        );
        expect(c.getByText("Custom placeholder")).toBeTruthy();
      });

      it("should not show React node placeholder when value is not empty", () => {
        const c = render(
          <Input.Text
            value="test"
            onChange={vi.fn()}
            placeholder={<span>Custom placeholder</span>}
          />,
        );
        expect(c.queryByText("Custom placeholder")).not.toBeTruthy();
      });
    });

    describe("cut value", () => {
      const mockWidths = (scrollWidth: number): void => {
        vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(
          scrollWidth,
        );
        vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(100);
      };

      afterEach(() => {
        vi.restoreAllMocks();
      });

      it("should mark a value that outruns the input as cut", () => {
        mockWidths(300);
        const c = render(<Input.Text value="A long value" onChange={vi.fn()} />);
        expect(c.getByRole("textbox").className).toContain("lyra--cut");
      });

      it("should not mark a value that fits the input as cut", () => {
        mockWidths(100);
        const c = render(<Input.Text value="Short" onChange={vi.fn()} />);
        expect(c.getByRole("textbox").className).not.toContain("lyra--cut");
      });

      it("should measure again when the value changes", () => {
        mockWidths(100);
        const c = render(<Input.Text value="Short" onChange={vi.fn()} />);
        mockWidths(300);
        c.rerender(<Input.Text value="A long value" onChange={vi.fn()} />);
        expect(c.getByRole("textbox").className).toContain("lyra--cut");
      });
    });

    describe("endContent", () => {
      it("should render end content", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} endContent="units" />);
        expect(c.getByText("units")).toBeTruthy();
      });

      it("should hold block content in the start and end content", () => {
        const c = render(
          <Input.Text
            value=""
            onChange={vi.fn()}
            startContent={<div>swatch</div>}
            endContent={<div>warning</div>}
          />,
        );
        expect(c.getByText("swatch").parentElement?.tagName).toBe("DIV");
        expect(c.getByText("warning").parentElement?.tagName).toBe("DIV");
      });

      it("should focus the input when the end content is pressed", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} endContent="units" />);
        fireEvent.mouseDown(c.getByText("units"));
        expect(document.activeElement).toBe(c.getByRole("textbox"));
      });
    });

    describe("preview", () => {
      it("should show the value as text", () => {
        const c = render(<Input.Text value="Hello" onChange={vi.fn()} preview />);
        expect(c.getByText("Hello")).toBeTruthy();
        expect(c.queryByRole("textbox")).toBeNull();
      });

      it("should keep a password hidden", () => {
        const c = render(
          <Input.Text value="hunter2" onChange={vi.fn()} preview type="password" />,
        );
        expect(c.queryByText("hunter2")).toBeNull();
        expect(c.getByRole("textbox").getAttribute("type")).toBe("password");
      });
    });

    describe("status", () => {
      it("should add status class when status is provided", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} status="error" />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--error");
      });

      it("should add success status class", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} status="success" />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--success");
      });

      it("should add warning status class", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} status="warning" />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--warning");
      });
    });

    describe("keyboard handlers", () => {
      it("should handle keyDown events", () => {
        const onKeyDown = vi.fn();
        const c = render(
          <Input.Text value="" onChange={vi.fn()} onKeyDown={onKeyDown} />,
        );
        const input = c.getByRole("textbox");
        fireEvent.keyDown(input, { key: "Escape" });
        expect(onKeyDown).toHaveBeenCalled();
      });

      it("should stop Escape at an input outside a modal", () => {
        const onKeyDown = vi.fn();
        render(
          <div onKeyDown={onKeyDown}>
            <Input.Text value="" onChange={vi.fn()} />
          </div>,
        );
        fireEvent.keyDown(screen.getByRole("textbox"), { key: "Escape" });
        expect(onKeyDown).not.toHaveBeenCalled();
      });
    });

    describe("custom color", () => {
      it("should apply custom outline color", () => {
        const c = render(<Input.Text value="" onChange={vi.fn()} color="#ff0000" />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra-btn--custom-color");
        expect(container?.style.getPropertyValue("--pluto-btn-color")).toBe(
          "255, 0, 0",
        );
      });
    });
  });

  describe("Numeric", () => {
    describe("Basic Rendering", () => {
      it("should render a numeric input with the provided value", () => {
        const c = render(<Input.Numeric value={42} onChange={vi.fn()} />);
        const input = c.getByRole("textbox");
        expect(input).toBeTruthy();
        expect((input as HTMLInputElement).value).toBe("42");
      });

      it("should render with medium size by default", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--height-medium");
      });

      it("should show drag handle by default", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} />);
        const dragButton = c.container.querySelector(".lyra-icon--drag")!;
        expect(dragButton).toBeTruthy();
      });
    });

    describe("size", () => {
      it("should render a small numeric input", () => {
        const c = render(<Input.Numeric size="small" value={0} onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--height-small");
      });

      it("should render a large numeric input", () => {
        const c = render(<Input.Numeric size="large" value={0} onChange={vi.fn()} />);
        const container = c.getByRole("textbox").parentElement;
        expect(container?.className).toContain("lyra--height-large");
      });
    });

    describe("onChange behavior", () => {
      preloadMath();

      it("should call onChange with parsed number", () => {
        const onChange = vi.fn();
        const c = render(<Input.Numeric value={0} onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "42" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith(42);
      });

      it("should handle mathematical expressions", async () => {
        const onChange = vi.fn();
        const c = render(<Input.Numeric value={0} onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "2 + 3" } });
        fireEvent.blur(input);
        await settleMath();
        expect(onChange).toHaveBeenCalledWith(5);
      });

      it("should reset to previous value on invalid input", async () => {
        const onChange = vi.fn();
        const c = render(<Input.Numeric value={42} onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "invalid" } });
        fireEvent.blur(input);
        await settleMath();
        expect((input as HTMLInputElement).value).toBe("42");
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should evaluate on Enter key", () => {
        const onChange = vi.fn();
        const c = render(<Input.Numeric value={0} onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "10" } });
        fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
        expect(onChange).toHaveBeenCalledWith(10);
      });
    });

    describe("bounds", () => {
      it.each([
        { name: "upper", value: "15", expected: 10 },
        { name: "lower", value: "-5", expected: 0 },
      ])("should clamp values to the $name bound", ({ value, expected }) => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric
            value={5}
            onChange={onChange}
            bounds={{ lower: 0, upper: 10 }}
          />,
        );
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith(expected);
      });
    });

    describe("disabled", () => {
      it("should still show drag handle when disabled", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} disabled />);
        const dragButton = c.container.querySelector(".lyra-input__drag-btn");
        expect(dragButton).toBeTruthy();
      });

      it("should disable the input when disabled is true", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} disabled />);
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.disabled).toBe(true);
      });

      it("should pass disabled to the drag button", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} disabled />);
        const dragButton = c.container.querySelector(".lyra-input__drag-btn");
        expect(dragButton?.className).toContain("--disabled");
      });

      it("should not call onChange when dragging the drag handle while disabled", () => {
        const onChange = vi.fn();
        // jsdom does not implement pointer capture APIs — define stubs so vi.spyOn
        // has a property to intercept.
        if (!HTMLElement.prototype.setPointerCapture)
          Object.defineProperty(HTMLElement.prototype, "setPointerCapture", {
            value: () => {},
            writable: true,
            configurable: true,
          });
        if (!HTMLElement.prototype.releasePointerCapture)
          Object.defineProperty(HTMLElement.prototype, "releasePointerCapture", {
            value: () => {},
            writable: true,
            configurable: true,
          });
        vi.spyOn(HTMLElement.prototype, "setPointerCapture").mockImplementation(
          vi.fn(),
        );
        vi.spyOn(HTMLElement.prototype, "releasePointerCapture").mockImplementation(
          vi.fn(),
        );
        const c = render(<Input.Numeric value={5} onChange={onChange} disabled />);
        const dragBtn = c.container.querySelector(
          ".lyra-input__drag-btn",
        ) as HTMLElement;
        expect(dragBtn).toBeTruthy();
        fireEvent.pointerDown(dragBtn, { pointerId: 1, clientX: 0, clientY: 0 });
        fireEvent.pointerMove(dragBtn, { clientX: 200, clientY: 0 });
        fireEvent.pointerUp(dragBtn, { pointerId: 1, clientX: 200, clientY: 0 });
        expect(onChange).not.toHaveBeenCalled();
      });
    });

    describe("showDragHandle", () => {
      it("should hide drag handle when showDragHandle is false", () => {
        const c = render(
          <Input.Numeric value={0} onChange={vi.fn()} showDragHandle={false} />,
        );
        const dragButton = c.container.querySelector(".lyra-input__drag-btn");
        expect(dragButton).not.toBeTruthy();
      });

      it("should hide drag handle when variant is preview", () => {
        const c = render(<Input.Numeric value={0} onChange={vi.fn()} preview />);
        const dragButton = c.container.querySelector(".lyra-input__drag-btn");
        expect(dragButton).not.toBeTruthy();
      });
    });

    describe("blur handler", () => {
      it("should call onBlur when provided", () => {
        const onBlur = vi.fn();
        const c = render(
          <Input.Numeric value={42} onChange={vi.fn()} onBlur={onBlur} />,
        );
        const input = c.getByRole("textbox");
        fireEvent.blur(input);
        expect(onBlur).toHaveBeenCalled();
      });
    });

    describe("emptyValue", () => {
      it("should render an empty string when the value equals emptyValue", () => {
        const c = render(
          <Input.Numeric value={-1} onChange={vi.fn()} emptyValue={-1} />,
        );
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.value).toBe("");
      });

      it("should render an empty string when the value and emptyValue are NaN", () => {
        const c = render(
          <Input.Numeric value={NaN} onChange={vi.fn()} emptyValue={NaN} />,
        );
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.value).toBe("");
      });

      it("should render the value when it does not equal emptyValue", () => {
        const c = render(
          <Input.Numeric value={3} onChange={vi.fn()} emptyValue={-1} />,
        );
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.value).toBe("3");
      });

      it("should show the placeholder when the value equals emptyValue", () => {
        const c = render(
          <Input.Numeric
            value={-1}
            onChange={vi.fn()}
            emptyValue={-1}
            placeholder="Auto"
          />,
        );
        const input = c.getByRole("textbox") as HTMLInputElement;
        expect(input.placeholder).toBe("Auto");
      });

      it("should emit emptyValue when the input is cleared and blurred", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric value={7} onChange={onChange} emptyValue={-1} />,
        );
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith(-1);
      });

      it("should emit a parsed number when typing overrides the empty state", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric value={-1} onChange={onChange} emptyValue={-1} />,
        );
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "5" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledWith(5);
      });

      it("should not emit emptyValue when the input is cleared and emptyValue is unset", () => {
        const onChange = vi.fn();
        const c = render(<Input.Numeric value={7} onChange={onChange} />);
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "" } });
        fireEvent.blur(input);
        expect(onChange).not.toHaveBeenCalled();
        expect((input as HTMLInputElement).value).toBe("7");
      });
    });
  });

  describe.each([
    { name: "Checkbox", Toggle: Input.Checkbox, variant: "checkbox" },
    { name: "Switch", Toggle: Input.Switch, variant: "switch" },
  ])("$name", ({ Toggle, variant }) => {
    const queryInput = (c: RenderResult): HTMLInputElement => {
      const input = c.container.querySelector<HTMLInputElement>(
        'input[type="checkbox"]',
      );
      if (input == null) throw new Error("no checkbox input");
      return input;
    };

    describe("Basic Rendering", () => {
      it("should render an unchecked checkbox input", () => {
        const c = render(<Toggle value={false} onChange={vi.fn()} />);
        expect(queryInput(c).checked).toBe(false);
      });

      it("should render with medium size by default", () => {
        const c = render(<Toggle value={false} onChange={vi.fn()} />);
        const container = c.container.querySelector("label");
        expect(container?.className).toContain("lyra--height-medium");
      });

      it("should render the indicator element", () => {
        const c = render(<Toggle value={false} onChange={vi.fn()} />);
        const indicator = c.container.querySelector(
          `.lyra-input__${variant}-indicator`,
        );
        expect(indicator).toBeTruthy();
      });
    });

    describe("size", () => {
      it.each(["small", "large"] as const)("should render a %s toggle", (size) => {
        const c = render(<Toggle size={size} value={false} onChange={vi.fn()} />);
        const container = c.container.querySelector("label");
        expect(container?.className).toContain(`lyra--height-${size}`);
      });
    });

    describe("value and onChange", () => {
      it("should render checked when value is true", () => {
        const c = render(<Toggle value onChange={vi.fn()} />);
        expect(queryInput(c).checked).toBe(true);
      });

      it("should call onChange with new boolean value", () => {
        const onChange = vi.fn();
        const c = render(<Toggle value={false} onChange={onChange} />);
        fireEvent.click(queryInput(c));
        expect(onChange).toHaveBeenCalledWith(true);
      });

      it("should toggle from true to false", () => {
        const onChange = vi.fn();
        const c = render(<Toggle value onChange={onChange} />);
        fireEvent.click(queryInput(c));
        expect(onChange).toHaveBeenCalledWith(false);
      });
    });

    describe("disabled", () => {
      it("should disable the input when disabled is true", () => {
        const c = render(<Toggle value={false} onChange={vi.fn()} disabled />);
        expect(queryInput(c).disabled).toBe(true);
      });
    });

    describe("styling", () => {
      it("should apply the variant CSS class", () => {
        const c = render(<Toggle value={false} onChange={vi.fn()} />);
        const container = c.container.querySelector("label");
        expect(container?.className).toContain(`lyra-input__${variant}`);
      });
    });
  });
});
