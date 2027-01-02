// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render } from "@testing-library/react";
import type { ComponentProps, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Primitive } from "@/schematic/node/general/input/primitive";
import { Command } from "@/vis/command";

interface InputProps extends Omit<ComponentProps<typeof Primitive.Input>, "draft"> {
  /** The text that the command channel reports, or null while it reports none. */
  value: string | null;
}

const Input = ({ value, ...rest }: InputProps): ReactElement => (
  <Primitive.Input {...rest} draft={Command.useDraft(value)} />
);

const inputOf = (container: HTMLElement): HTMLInputElement => {
  const input = container.querySelector("input");
  if (input == null) throw new Error("expected an input");
  return input;
};

const type = (container: HTMLElement, value: string): void =>
  void fireEvent.change(inputOf(container), { target: { value } });

describe("input symbol", () => {
  describe("activation delay", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    it("should send on a plain click without a delay", () => {
      const onSend = vi.fn();
      const { container, getByText, queryByText } = render(
        <Input value="hi" onSend={onSend} />,
      );
      expect(queryByText("Set")).toBeNull();
      type(container, "bye");
      fireEvent.click(getByText("Set"));
      expect(onSend).toHaveBeenCalledWith("bye");
    });

    it("should send nothing from an input that was disabled after an edit", () => {
      const onSend = vi.fn();
      const r = render(<Input value="hi" onSend={onSend} />);
      type(r.container, "bye");
      r.rerender(<Input value="hi" onSend={onSend} disabled />);
      fireEvent.click(r.getByText("Set"));
      expect(onSend).not.toHaveBeenCalled();
    });

    it("should swallow a click shorter than the delay", () => {
      const onSend = vi.fn();
      const { container, getByText } = render(
        <Input
          value="hi"
          onSend={onSend}
          onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
        />,
      );
      type(container, "bye");
      const btn = getByText("Set");
      fireEvent.mouseDown(btn);
      fireEvent.mouseUp(document);
      fireEvent.click(btn);
      vi.advanceTimersByTime(1000);
      expect(onSend).not.toHaveBeenCalled();
    });

    it("should send after the delay while the button stays held", () => {
      const onSend = vi.fn();
      const { container, getByText } = render(
        <Input
          value="hi"
          onSend={onSend}
          onClickDelay={TimeSpan.milliseconds(500).nanoseconds}
        />,
      );
      type(container, "bye");
      fireEvent.mouseDown(getByText("Set"));
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(onSend).toHaveBeenCalledWith("bye");
    });
  });

  describe("draft", () => {
    const isDirty = (container: HTMLElement): boolean =>
      container
        .querySelector(".pluto-command-field")
        ?.classList.contains("pluto--dirty") ?? false;

    it("should mark the field dirty while an edit waits, also one back to the target", () => {
      const { container } = render(<Input value="hi" onSend={vi.fn()} />);
      expect(isDirty(container)).toBe(false);
      type(container, "bye");
      expect(isDirty(container)).toBe(true);
      type(container, "hi");
      expect(isDirty(container)).toBe(true);
    });

    const sendBye = (onSend: (value: string) => void) => {
      const r = render(<Input value="hi" onSend={onSend} />);
      const input = inputOf(r.container);
      fireEvent.change(input, { target: { value: "bye" } });
      fireEvent.click(r.getByText("Set"));
      return { ...r, input };
    };

    it("should keep the sent value until the target reports it", () => {
      const onSend = vi.fn();
      const { container, input, rerender } = sendBye(onSend);
      expect(onSend).toHaveBeenCalledExactlyOnceWith("bye");
      expect(input.value).toBe("bye");
      expect(isDirty(container)).toBe(true);
      rerender(<Input value="bye" onSend={onSend} />);
      expect(input.value).toBe("bye");
      expect(isDirty(container)).toBe(false);
    });

    it("should send the sent value again on a second Set during the wait", () => {
      const onSend = vi.fn();
      const { getByText } = sendBye(onSend);
      fireEvent.click(getByText("Set"));
      expect(onSend.mock.calls).toEqual([["bye"], ["bye"]]);
    });

    it("should settle an empty value sent over an empty target", () => {
      const onSend = vi.fn();
      const { container, getByText } = render(<Input value="" onSend={onSend} />);
      const input = inputOf(container);
      fireEvent.change(input, { target: { value: "x" } });
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.click(getByText("Set"));
      expect(onSend).toHaveBeenCalledExactlyOnceWith("");
      expect(isDirty(container)).toBe(false);
    });

    it("should keep the edit through a new target when the text did not go out", () => {
      const onSend = vi.fn(() => false);
      const { container, input, rerender } = sendBye(onSend);
      rerender(<Input value="other" onSend={onSend} />);
      expect(input.value).toBe("bye");
      expect(isDirty(container)).toBe(true);
    });

    it("should follow the target once it reports another value", () => {
      const onSend = vi.fn();
      const { container, input, rerender } = sendBye(onSend);
      rerender(<Input value="other" onSend={onSend} />);
      expect(input.value).toBe("other");
      expect(isDirty(container)).toBe(false);
    });

    describe("the dashes", () => {
      it("should show while no command is known", () => {
        const { container } = render(<Input value={null} />);
        expect(inputOf(container).placeholder).toBe("--");
      });

      it("should not stand in for empty text that was sent", () => {
        const { container } = render(<Input value="" />);
        expect(inputOf(container).placeholder).toBe("");
      });

      it("should not stand in for empty text that waits to be sent", () => {
        const onSend = vi.fn();
        const { container, getByText } = render(<Input value={null} onSend={onSend} />);
        type(container, "x");
        type(container, "");
        expect(inputOf(container).placeholder).toBe("");
        fireEvent.click(getByText("Set"));
        expect(onSend).toHaveBeenCalledExactlyOnceWith("");
      });

      it("should not come back while sent empty text is on its way", () => {
        const { container, getByText, rerender } = render(<Input value={null} />);
        type(container, "x");
        type(container, "");
        fireEvent.click(getByText("Set"));
        expect(inputOf(container).placeholder).toBe("");
        expect(isDirty(container)).toBe(true);
        rerender(<Input value="" />);
        expect(inputOf(container).placeholder).toBe("");
        expect(isDirty(container)).toBe(false);
      });
    });

    describe("Esc", () => {
      const esc = (container: HTMLElement): void => {
        const input = inputOf(container);
        act(() => input.focus());
        fireEvent.keyDown(input, { key: "Escape" });
      };

      it.each([
        ["the last command", "hi"],
        ["no command", null],
      ])("should bring back %s after a click elsewhere", (_, value) => {
        const onSend = vi.fn();
        const { container } = render(<Input value={value} onSend={onSend} />);
        type(container, "bye");
        act(() => inputOf(container).blur());
        expect(inputOf(container).value).toBe("bye");
        esc(container);
        expect(inputOf(container).value).toBe(value ?? "");
        expect(isDirty(container)).toBe(false);
        expect(onSend).not.toHaveBeenCalled();
      });

      it("should keep a command that is on its way", () => {
        const { container, input } = sendBye(vi.fn());
        type(container, "later");
        esc(container);
        expect(input.value).toBe("bye");
      });
    });
  });
});
