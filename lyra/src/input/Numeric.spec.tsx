// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mustAt } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, type RenderResult } from "@testing-library/react";
import { type ReactElement, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { CSS } from "@/css";
import { Input } from "@/input";
import { preloadMath, settleMath } from "@/testutil";

// The drag button ignores movement inside its threshold, then scales what is left, so a
// drag to x carries a value of (x - THRESHOLD) at a unit scale.
const THRESHOLD = 15;
const UNIT_SCALE = { x: 1, y: 1 };

const dragButtonOf = (c: RenderResult): HTMLElement => {
  const el = c.container.querySelector<HTMLElement>(`.${CSS.BE("input", "drag-btn")}`);
  if (el == null) throw new Error("no drag button rendered");
  return el;
};

const pointer = (x: number) => ({
  pointerId: 1,
  button: 0,
  isPrimary: true,
  clientX: x,
  clientY: 0,
});

// A drag sends its moves once per frame, so each move below runs the next frame.
const dragTo = (el: HTMLElement, ...xs: number[]): void => {
  fireEvent.pointerDown(el, pointer(0));
  for (const x of xs) {
    fireEvent.pointerMove(el, pointer(x));
    act(() => {
      vi.advanceTimersToNextFrame();
    });
  }
};

const release = (el: HTMLElement, x: number): void => {
  fireEvent.pointerUp(el, pointer(x));
};

describe("Input.Numeric", () => {
  preloadMath();

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should mark its input as numeric so forms can narrow it", () => {
    const c = render(<Input.Numeric value={0} onChange={vi.fn()} />);
    expect(c.container.querySelector(`.${CSS.BM("input", "numeric")}`)).not.toBeNull();
  });

  it("should name its drag handle apart from the field", () => {
    const c = render(
      <Input.Item label="Rate">
        <Input.Numeric value={0} onChange={vi.fn()} />
      </Input.Item>,
    );
    expect(c.getByRole("button", { name: "Drag to adjust" })).toBe(dragButtonOf(c));
    expect(c.getAllByLabelText("Rate")).toEqual([c.getByRole("textbox")]);
  });

  describe("drag handle", () => {
    it("should emit a change per drag frame by default", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric value={0} onChange={onChange} dragScale={UNIT_SCALE} />,
      );
      dragTo(dragButtonOf(c), 100, 200);
      expect(onChange.mock.calls.map(([v]) => v)).toEqual([
        100 - THRESHOLD,
        200 - THRESHOLD,
      ]);
    });

    it("should keep the fraction of a drag when the input is not an integer", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          dragScale={{ x: 0.01, y: 0.01 }}
        />,
      );
      dragTo(dragButtonOf(c), 25);
      expect(onChange).toHaveBeenLastCalledWith(0.1);
    });

    it("should trim float noise from a fractional drag", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric value={0} onChange={onChange} dragScale={{ x: 0.1, y: 0.1 }} />,
      );
      dragTo(dragButtonOf(c), THRESHOLD + 3);
      expect(onChange).toHaveBeenLastCalledWith(0.3);
    });

    it("should round a drag when the input is an integer", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          dragScale={{ x: 0.25, y: 0.25 }}
          integer
        />,
      );
      dragTo(dragButtonOf(c), 25);
      expect(onChange).toHaveBeenLastCalledWith(3);
    });

    it("should report the start and the end of a drag around its changes", () => {
      const onChange = vi.fn();
      const onDragStart = vi.fn();
      const onDragEnd = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          onDragStart={onDragStart}
          onDragEnd={onDragEnd}
          dragScale={UNIT_SCALE}
        />,
      );
      const btn = dragButtonOf(c);
      dragTo(btn, 100);
      expect(onDragStart).toHaveBeenCalledOnce();
      expect(onDragEnd).not.toHaveBeenCalled();
      release(btn, 100);
      expect(onDragEnd).toHaveBeenCalledOnce();
      const start = mustAt(onDragStart.mock.invocationCallOrder, 0);
      const change = mustAt(onChange.mock.invocationCallOrder, 0);
      const end = mustAt(onDragEnd.mock.invocationCallOrder, 0);
      expect(start).toBeLessThan(change);
      expect(change).toBeLessThan(end);
    });

    it("should report no drag while disabled", () => {
      const onDragStart = vi.fn();
      const onDragEnd = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={vi.fn()}
          onDragStart={onDragStart}
          onDragEnd={onDragEnd}
          disabled
        />,
      );
      const btn = dragButtonOf(c);
      dragTo(btn, 100);
      release(btn, 100);
      expect(onDragStart).not.toHaveBeenCalled();
      expect(onDragEnd).not.toHaveBeenCalled();
    });

    it("should reset the value on a double click", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={2} onChange={onChange} resetValue={0} />);
      fireEvent.doubleClick(dragButtonOf(c));
      expect(onChange).toHaveBeenCalledWith(0);
    });

    it("should not change a mixed value on a double click with no reset value", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={undefined} onChange={onChange} />);
      fireEvent.doubleClick(dragButtonOf(c));
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should not reset the value on a double click while disabled", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric value={2} onChange={onChange} resetValue={0} disabled />,
      );
      fireEvent.doubleClick(dragButtonOf(c));
      expect(onChange).not.toHaveBeenCalled();
    });

    describe("onlyChangeOnBlur", () => {
      it("should not emit while the drag is in progress", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric
            value={0}
            onChange={onChange}
            dragScale={UNIT_SCALE}
            onlyChangeOnBlur
          />,
        );
        dragTo(dragButtonOf(c), 100, 200);
        expect(onChange).not.toHaveBeenCalled();
      });

      it("should show the dragged value in the input while the drag is in progress", () => {
        const c = render(
          <Input.Numeric
            value={0}
            onChange={vi.fn()}
            dragScale={UNIT_SCALE}
            onlyChangeOnBlur
          />,
        );
        dragTo(dragButtonOf(c), 100);
        expect((c.getByRole("textbox") as HTMLInputElement).value).toEqual(
          `${100 - THRESHOLD}`,
        );
      });

      it("should emit once with the final value when the drag is released", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric
            value={0}
            onChange={onChange}
            dragScale={UNIT_SCALE}
            onlyChangeOnBlur
          />,
        );
        const btn = dragButtonOf(c);
        dragTo(btn, 100, 200);
        release(btn, 200);
        expect(onChange).toHaveBeenCalledOnce();
        expect(onChange).toHaveBeenCalledWith(200 - THRESHOLD);
      });

      it("should clamp the released value to the bounds", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric
            value={0}
            onChange={onChange}
            bounds={{ lower: 0, upper: 50 }}
            dragScale={UNIT_SCALE}
            onlyChangeOnBlur
          />,
        );
        const btn = dragButtonOf(c);
        dragTo(btn, 100, 200);
        release(btn, 200);
        expect(onChange).toHaveBeenCalledOnce();
        expect(onChange).toHaveBeenCalledWith(50);
      });

      it("should report the end of a drag after its change", () => {
        const onChange = vi.fn();
        const onDragEnd = vi.fn();
        const c = render(
          <Input.Numeric
            value={0}
            onChange={onChange}
            onDragEnd={onDragEnd}
            dragScale={UNIT_SCALE}
            onlyChangeOnBlur
          />,
        );
        const btn = dragButtonOf(c);
        dragTo(btn, 100);
        release(btn, 100);
        const change = mustAt(onChange.mock.invocationCallOrder, 0);
        const end = mustAt(onDragEnd.mock.invocationCallOrder, 0);
        expect(change).toBeLessThan(end);
      });

      it("should emit the typed value on blur", () => {
        const onChange = vi.fn();
        const c = render(
          <Input.Numeric value={0} onChange={onChange} onlyChangeOnBlur />,
        );
        const input = c.getByRole("textbox");
        fireEvent.change(input, { target: { value: "42" } });
        fireEvent.blur(input);
        expect(onChange).toHaveBeenCalledOnce();
        expect(onChange).toHaveBeenCalledWith(42);
      });
    });
  });

  describe("absent value", () => {
    it("should render empty when the value is absent", () => {
      const c = render(<Input.Numeric value={undefined} onChange={vi.fn()} />);
      expect((c.getByRole("textbox") as HTMLInputElement).value).toEqual("");
    });

    it("should stay absent when the input blurs empty", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={undefined} onChange={onChange} />);
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: "x" } });
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.blur(input);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should emit the empty value when the input blurs empty", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric value={undefined} onChange={onChange} emptyValue={-1} />,
      );
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: "x" } });
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.blur(input);
      expect(onChange).toHaveBeenCalledWith(-1);
    });

    it("should call onClear when the user empties a set value", () => {
      const onChange = vi.fn();
      const onClear = vi.fn();
      const c = render(
        <Input.Numeric value={7} onChange={onChange} onClear={onClear} />,
      );
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.blur(input);
      expect(onClear).toHaveBeenCalledTimes(1);
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should revert an emptied set value without onClear", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={7} onChange={onChange} />);
      const input = c.getByRole("textbox") as HTMLInputElement;
      fireEvent.change(input, { target: { value: "" } });
      fireEvent.blur(input);
      expect(onChange).not.toHaveBeenCalled();
      expect(input.value).toEqual("7");
    });

    it("should emit a typed value from an absent one", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={undefined} onChange={onChange} />);
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: "7" } });
      fireEvent.blur(input);
      expect(onChange).toHaveBeenCalledWith(7);
    });
  });

  describe("escape", () => {
    const enterExpression = (c: RenderResult): HTMLInputElement => {
      const input = c.getByRole("textbox") as HTMLInputElement;
      input.focus();
      fireEvent.change(input, { target: { value: "2 * 60" } });
      fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
      return input;
    };

    it("should commit an expression on Enter", async () => {
      const onChange = vi.fn();
      enterExpression(render(<Input.Numeric value={5} onChange={onChange} />));
      await settleMath();
      expect(onChange).toHaveBeenCalledWith(120);
    });

    it("should drop an expression still evaluating when Esc is pressed", async () => {
      const onChange = vi.fn();
      const input = enterExpression(
        render(<Input.Numeric value={5} onChange={onChange} />),
      );
      fireEvent.keyDown(input, { key: "Escape" });
      await settleMath();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should discard typed text instead of committing it", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={5} onChange={onChange} />);
      const input = c.getByRole("textbox") as HTMLInputElement;
      input.focus();
      fireEvent.change(input, { target: { value: "15" } });
      fireEvent.keyDown(input, { key: "Escape" });
      expect(onChange).not.toHaveBeenCalled();
      expect(input.value).toEqual("5");
    });

    it("should still discard typed text for a caller that handles keys", () => {
      const onChange = vi.fn();
      const onKeyDown = vi.fn();
      const c = render(
        <Input.Numeric value={10} onChange={onChange} onKeyDown={onKeyDown} />,
      );
      const input = c.getByRole("textbox") as HTMLInputElement;
      act(() => input.focus());
      fireEvent.change(input, { target: { value: "25" } });
      fireEvent.keyDown(input, { key: "Escape" });
      expect(onKeyDown).toHaveBeenCalledOnce();
      expect(input.value).toBe("10");
      expect(onChange).not.toHaveBeenCalled();
    });
  });

  describe("expression", () => {
    const KEYS = ["a", "b", "c"];

    // Types the expression into a row of an Input.Table, then runs the action while
    // the expression evaluates. Returns the rows after the commit.
    const commitInTable = async (
      typedRow: number,
      act: (c: RenderResult) => void,
      keyed = false,
    ): Promise<number[][] | undefined> => {
      const rows: number[][][] = [];
      const Rows = (): ReactElement => {
        const [value, setValue] = useState<[string, number][]>([
          ["a", 1],
          ["b", 2],
          ["c", 3],
        ]);
        rows.push(value.map(([, v]) => [v]));
        return (
          <Input.Table
            value={value.map(([, v]) => [v])}
            onChange={(next) =>
              setValue(
                next.map(([v], i) => [
                  value[i]?.[0] ?? KEYS[i] ?? String(i),
                  v as number,
                ]),
              )
            }
            onRemove={(i) => setValue(value.filter((_, j) => j !== i))}
            rowKey={keyed ? (i) => mustAt(value, i)[0] : undefined}
          >
            <Input.TableColumn name="Value" />
          </Input.Table>
        );
      };
      const c = render(<Rows />);
      const input = c.getAllByRole("textbox")[typedRow] as HTMLInputElement;
      input.focus();
      fireEvent.change(input, { target: { value: "2 * 3" } });
      fireEvent.blur(input);
      act(c);
      await settleMath();
      return rows.at(-1);
    };

    const remove = (row: number) => (c: RenderResult) =>
      fireEvent.click(mustAt(c.getAllByRole("row"), row + 1).querySelector("button")!);

    it("should keep a row that an add appends while the expression evaluates", async () => {
      const rows = await commitInTable(0, (c) =>
        fireEvent.click(c.getByText(/Add row/)),
      );
      expect(rows).toEqual([[6], [2], [3], [0]]);
    });

    it("should commit into the typed row when a keyed row above it is removed", async () => {
      expect(await commitInTable(1, remove(0), true)).toEqual([[6], [3]]);
    });

    it("should drop the commit when the typed keyed row is removed", async () => {
      expect(await commitInTable(1, remove(1), true)).toEqual([[1], [3]]);
    });

    it("should drop the commit when a remove shifts rows that have no key", async () => {
      expect(await commitInTable(1, remove(0))).toEqual([[2], [3]]);
    });

    it("should drop the commit when the typed row with no key is removed", async () => {
      expect(await commitInTable(2, remove(2))).toEqual([[1], [2]]);
    });

    it("should keep text typed while an invalid expression evaluates", async () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={5} onChange={onChange} />);
      const input = c.getByRole("textbox") as HTMLInputElement;
      input.focus();
      fireEvent.change(input, { target: { value: "2 *" } });
      fireEvent.keyDown(input, { key: "Enter", code: "Enter" });
      fireEvent.change(input, { target: { value: "7" } });
      await settleMath();
      expect(input.value).toBe("7");
      fireEvent.blur(input);
      expect(onChange).toHaveBeenCalledExactlyOnceWith(7);
    });

    it("should commit to the onChange of the render where the edit ended", async () => {
      const first = vi.fn();
      const second = vi.fn();
      const c = render(<Input.Numeric value={1} onChange={first} />);
      const input = c.getByRole("textbox") as HTMLInputElement;
      input.focus();
      fireEvent.change(input, { target: { value: "50 + 50" } });
      fireEvent.blur(input);
      c.rerender(<Input.Numeric value={1} onChange={second} />);
      await settleMath();
      expect(first).toHaveBeenCalledExactlyOnceWith(100);
      expect(second).not.toHaveBeenCalled();
    });
  });

  describe("unit", () => {
    const commit = (typed: string, unit?: string) => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={5} onChange={onChange} unit={unit} />);
      const input = c.getByRole("textbox") as HTMLInputElement;
      fireEvent.change(input, { target: { value: typed } });
      fireEvent.blur(input);
      return { onChange, input };
    };

    it.each([
      { typed: "1 kHz", unit: "Hz", expected: 1000 },
      { typed: "1.1 kHz", unit: "Hz", expected: 1100 },
      { typed: "2.2 kHz", unit: "Hz", expected: 2200 },
      { typed: "5 ms", unit: "s", expected: 0.005 },
      { typed: "500 mV", unit: "V", expected: 0.5 },
      { typed: "4 mA", unit: "A", expected: 0.004 },
      { typed: "350 Ω", unit: "Ω", expected: 350 },
      { typed: "2 kΩ", unit: "Ω", expected: 2000 },
      { typed: "2 kΩ", unit: "Ω", expected: 2000 },
      { typed: "350 Ω", unit: "Ω", expected: 350 },
      { typed: "2 kohm", unit: "Ω", expected: 2000 },
      { typed: "1 MΩ", unit: "Ω", expected: 1e6 },
      { typed: "0.5 rad", unit: "deg", expected: 28.6478897565 },
      { typed: "1 V/Pa", unit: "mV/Pa", expected: 1000 },
    ])(
      "should commit $typed in $unit as $expected",
      async ({ typed, unit, expected }) => {
        const { onChange } = commit(typed, unit);
        await settleMath();
        expect(onChange).toHaveBeenCalledWith(expected);
      },
    );

    it("should leave the shared mathjs instance without Ω", async () => {
      commit("2 kΩ", "Ω");
      await settleMath();
      const { evaluate } = await import("mathjs");
      expect(() => evaluate("2 kΩ")).toThrow();
    });

    it("should commit a plain number as is", () => {
      expect(commit("20", "Hz").onChange).toHaveBeenCalledWith(20);
    });

    it("should trim float error from an expression without a unit", async () => {
      const { onChange } = commit("3 * 0.1");
      await settleMath();
      expect(onChange).toHaveBeenCalledWith(0.3);
    });

    it.each([
      { typed: "2^53", expected: 2 ** 53 },
      { typed: "123456789012345+1", expected: 123456789012346 },
    ])("should commit the integer $typed exactly", async ({ typed, expected }) => {
      const { onChange } = commit(typed);
      await settleMath();
      expect(onChange).toHaveBeenCalledWith(expected);
    });

    it("should revert a value in a unit that does not convert", async () => {
      const { onChange, input } = commit("5 ms", "Hz");
      await settleMath();
      expect(onChange).not.toHaveBeenCalled();
      expect(input.value).toEqual("5");
    });

    it.each([
      { typed: "1 / 0" },
      { typed: "-1 / 0" },
      { typed: "Infinity" },
      { typed: "1 / 0 kHz", unit: "Hz" },
    ])("should revert $typed, which is not finite", async ({ typed, unit }) => {
      const { onChange, input } = commit(typed, unit);
      await settleMath();
      expect(onChange).not.toHaveBeenCalled();
      expect(input.value).toEqual("5");
    });

    it("should revert a value with a unit when the input has no unit", async () => {
      const { onChange, input } = commit("1 kHz");
      await settleMath();
      expect(onChange).not.toHaveBeenCalled();
      expect(input.value).toEqual("5");
    });
  });

  describe("bounds", () => {
    it("should clamp a typed value to bounds that moved after mount", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          bounds={{ lower: 0, upper: 100 }}
        />,
      );
      c.rerender(
        <Input.Numeric
          value={0}
          onChange={onChange}
          bounds={{ lower: 0, upper: 50 }}
        />,
      );
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: "80" } });
      fireEvent.blur(input);
      expect(onChange).toHaveBeenCalledWith(50);
    });

    it("should clamp a dragged value to bounds that moved after mount", () => {
      const onChange = vi.fn();
      const rest = { value: 0, onChange, dragScale: UNIT_SCALE };
      const c = render(<Input.Numeric {...rest} bounds={{ lower: 0, upper: 100 }} />);
      c.rerender(<Input.Numeric {...rest} bounds={{ lower: 0, upper: 50 }} />);
      dragTo(dragButtonOf(c), 100);
      expect(onChange).toHaveBeenLastCalledWith(50);
    });
  });

  describe("integer", () => {
    const commit = (typed: string, integer?: boolean) => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          integer={integer}
          bounds={{ lower: 1, upper: 20 }}
        />,
      );
      const input = c.getByRole("textbox");
      fireEvent.change(input, { target: { value: typed } });
      fireEvent.blur(input);
      return onChange;
    };

    it("should commit a typed fraction as is by default", () => {
      expect(commit("2.4")).toHaveBeenCalledWith(2.4);
    });

    it.each([
      { typed: "2.4", expected: 2 },
      { typed: "2.5", expected: 3 },
      { typed: "0.4", expected: 1 },
      { typed: "20.6", expected: 20 },
    ])("should round a typed $typed to $expected", ({ typed, expected }) => {
      expect(commit(typed, true)).toHaveBeenCalledWith(expected);
    });

    it("should round an evaluated expression", async () => {
      const onChange = commit("7 / 2", true);
      await settleMath();
      expect(onChange).toHaveBeenCalledWith(4);
    });

    it("should round a pasted fraction", () => {
      const onChange = vi.fn();
      const c = render(<Input.Numeric value={0} onChange={onChange} integer />);
      const input = c.getByRole("textbox");
      fireEvent.paste(input, { clipboardData: { getData: () => "3.7" } });
      fireEvent.change(input, { target: { value: "3.7" } });
      fireEvent.blur(input);
      expect(onChange).toHaveBeenCalledWith(4);
    });

    it("should commit a dragged value as a whole number", () => {
      const onChange = vi.fn();
      const c = render(
        <Input.Numeric
          value={0}
          onChange={onChange}
          integer
          dragScale={{ x: 0.5, y: 0.5 }}
        />,
      );
      dragTo(dragButtonOf(c), THRESHOLD + 5);
      for (const [v] of onChange.mock.calls) expect(Number.isInteger(v)).toBe(true);
      expect(onChange).toHaveBeenCalled();
    });
  });
});
