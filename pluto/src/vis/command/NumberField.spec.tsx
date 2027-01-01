// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { preloadMath, settleMath } from "@synnaxlabs/lyra/testutil";
import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Command } from "@/vis/command";

interface FieldProps extends Omit<Command.NumberFieldProps, "draft"> {
  /** The value that the command channel reports, or null when none is known. */
  target: number | null;
}

const Field = ({ target, ...rest }: FieldProps): ReactElement => (
  <Command.NumberField {...rest} draft={Command.useDraft(target)} />
);

const setup = (
  props: Partial<Omit<FieldProps, "onSend">> & { refuse?: boolean } = {},
) => {
  const { refuse = false, ...rest } = props;
  const sent: number[] = [];
  const onSend = (v: number): boolean => {
    sent.push(v);
    return !refuse;
  };
  const ui = (target: number | null) => (
    <Field {...rest} target={target} onSend={onSend} />
  );
  const { container, rerender } = render(
    ui(props.target === undefined ? 70 : props.target),
  );
  const input = screen.getByRole<HTMLInputElement>("textbox");
  const set = () => screen.getByText("Set");
  return {
    sent,
    input,
    set,
    hasSet: () => screen.queryByText("Set") != null,
    dirty: () => container.querySelector(".pluto--dirty") != null,
    step: (name: string) => screen.getByRole<HTMLButtonElement>("button", { name }),
    type: (text: string) => {
      act(() => input.focus());
      fireEvent.input(input, { target: { value: text } });
    },
    /** Types the text and starts a press on Set, which blurs the input. */
    typeAndPress: (text: string) => {
      act(() => input.focus());
      fireEvent.input(input, { target: { value: "7" } });
      fireEvent.input(input, { target: { value: text } });
      fireEvent.mouseDown(set());
    },
    click: () => fireEvent.click(set()),
    report: (value: number) => rerender(ui(value)),
  };
};

describe("Command.NumberField", () => {
  preloadMath();

  describe("Set", () => {
    it("should show only while an edit waits or a command is on its way", () => {
      const f = setup();
      expect(f.hasSet()).toBe(false);
      f.type("80");
      expect(f.hasSet()).toBe(true);
      fireEvent.mouseDown(f.set());
      f.click();
      expect(f.sent).toEqual([80]);
      expect(f.hasSet()).toBe(true);
      f.report(80);
      expect(f.hasSet()).toBe(false);
    });

    it("should leave when the edit is thrown away", () => {
      const f = setup();
      f.type("80");
      fireEvent.keyDown(f.input, { key: "Escape" });
      act(() => f.input.blur());
      expect(f.input.value).toBe("70");
      expect(f.hasSet()).toBe(false);
    });

    it("should take the room of the units", () => {
      const f = setup({ units: "psi" });
      expect(screen.queryByText("psi")).not.toBeNull();
      f.type("80");
      expect(screen.queryByText("psi")).toBeNull();
    });

    it("should mark a repeat of the last value as an edit", () => {
      const f = setup();
      expect(f.dirty()).toBe(false);
      f.typeAndPress("70");
      expect(f.dirty()).toBe(true);
      f.click();
      expect(f.sent).toEqual([70]);
      expect(f.dirty()).toBe(false);
    });
  });

  describe("with no command yet", () => {
    it("should show dashes in place of a number, and send nothing", () => {
      const f = setup({ target: null });
      expect(f.input.value).toBe("");
      expect(f.input.placeholder).toBe("--");
      expect(f.hasSet()).toBe(false);
    });
  });

  describe("Esc", () => {
    const esc = (f: ReturnType<typeof setup>): void => {
      act(() => f.input.focus());
      fireEvent.keyDown(f.input, { key: "Escape" });
    };

    const expectDropped = (f: ReturnType<typeof setup>, value: string): void => {
      expect(f.input.value).toBe(value);
      expect(f.hasSet()).toBe(false);
      expect(f.sent).toEqual([]);
    };

    it.each([
      [
        "Enter",
        (f: ReturnType<typeof setup>) => fireEvent.keyDown(f.input, { key: "Enter" }),
      ],
      ["a click elsewhere", (f: ReturnType<typeof setup>) => act(() => f.input.blur())],
    ])("should drop a number that %s kept, and show the last command", (_, keep) => {
      const f = setup();
      f.type("80");
      keep(f);
      expect(f.input.value).toBe("80");
      esc(f);
      expectDropped(f, "70");
    });

    it("should drop the steps that wait", () => {
      const f = setup({ step: 5 });
      fireEvent.click(f.step("Increase by 5"));
      fireEvent.click(f.step("Increase by 5"));
      expect(f.input.value).toBe("80");
      esc(f);
      expectDropped(f, "70");
    });

    it("should bring the dashes back when there was no command", () => {
      const f = setup({ target: null });
      f.type("80");
      act(() => f.input.blur());
      esc(f);
      expectDropped(f, "");
    });

    it("should drop an expression that still evaluates", async () => {
      const f = setup();
      f.type("2 * 40");
      act(() => f.input.blur());
      esc(f);
      await settleMath();
      expectDropped(f, "70");
    });

    it("should keep a command that is on its way", () => {
      const f = setup();
      f.typeAndPress("80");
      f.click();
      f.type("90");
      act(() => f.input.blur());
      esc(f);
      expect(f.input.value).toBe("80");
      expect(f.sent).toEqual([80]);
    });
  });

  describe("text that is no number", () => {
    it.each(["80 psi", "1,000", "abc"])("should send nothing for %s", async (text) => {
      const f = setup();
      f.typeAndPress(text);
      await settleMath();
      expect(f.input.value).toBe("70");
      if (f.hasSet()) f.click();
      expect(f.sent).toEqual([]);
    });

    it("should not send a staged number for later text", async () => {
      const f = setup();
      f.type("90");
      fireEvent.keyDown(f.input, { key: "Enter" });
      f.typeAndPress("80 psi");
      await settleMath();
      expect(f.input.value).toBe("90");
      f.click();
      expect(f.sent).toEqual([]);
      fireEvent.mouseDown(f.set());
      f.click();
      expect(f.sent).toEqual([90]);
    });

    it("should send nothing from a field that the user cleared", () => {
      const f = setup();
      f.typeAndPress("");
      if (f.hasSet()) f.click();
      expect(f.sent).toEqual([]);
    });
  });

  it("should send nothing while a typed expression evaluates", async () => {
    const f = setup();
    f.typeAndPress("2 * 40");
    f.click();
    expect(f.sent).toEqual([]);
    await settleMath();
    expect(f.input.value).toBe("80");
    f.click();
    expect(f.sent).toEqual([80]);
  });

  describe("another writer", () => {
    it("should send no value that it commands during the press", () => {
      const f = setup();
      f.typeAndPress("70");
      f.report(75);
      f.click();
      expect(f.sent).toEqual([]);
    });

    it("should send a typed number that its command does not match", () => {
      const f = setup();
      f.typeAndPress("80");
      f.report(75);
      f.click();
      expect(f.sent).toEqual([80]);
    });

    it("should send from the keyboard after a press that left the button", () => {
      const f = setup();
      f.type("80");
      fireEvent.mouseDown(f.set());
      fireEvent.mouseLeave(f.set());
      fireEvent.mouseUp(document);
      f.report(75);
      fireEvent.keyDown(f.set(), { key: "Enter" });
      f.click();
      expect(f.sent).toEqual([80]);
    });

    describe("hold", () => {
      beforeEach(() => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }));
      afterEach(() => vi.useRealTimers());

      const hold = (f: ReturnType<typeof setup>, typed: string): void => {
        f.type(typed);
        fireEvent.mouseDown(f.set());
        fireEvent.mouseLeave(f.set());
      };
      const finish = (): void =>
        act(() => {
          vi.advanceTimersByTime(500);
        });
      const onClickDelay = TimeSpan.milliseconds(500).nanoseconds;

      it("should send the edit that the hold began on, also off the button", () => {
        const f = setup({ onClickDelay });
        hold(f, "80");
        f.report(75);
        expect(f.sent).toEqual([]);
        finish();
        expect(f.sent).toEqual([80]);
      });

      it("should send nothing when its command drops the edit during the hold", () => {
        const f = setup({ onClickDelay });
        hold(f, "70");
        f.report(75);
        finish();
        expect(f.sent).toEqual([]);
      });

      it.each(["80", "70"])("should send nothing when Esc drops %s", (typed) => {
        const f = setup({ onClickDelay });
        f.type("7");
        hold(f, typed);
        act(() => f.input.focus());
        fireEvent.keyDown(f.input, { key: "Escape" });
        finish();
        expect(f.sent).toEqual([]);
      });

      it("should not send a staged number for later text that is no number", () => {
        const f = setup({ onClickDelay });
        f.type("90");
        fireEvent.keyDown(f.input, { key: "Enter" });
        hold(f, "");
        finish();
        expect(f.sent).toEqual([]);
      });
    });
  });

  describe("step buttons", () => {
    it("should show none without a step", () => {
      setup();
      expect(screen.queryAllByRole("button")).toHaveLength(0);
    });

    it("should change the edit and send nothing", () => {
      const f = setup({ step: 5 });
      fireEvent.click(f.step("Increase by 5"));
      expect(f.input.value).toBe("75");
      expect(f.sent).toEqual([]);
      f.click();
      expect(f.sent).toEqual([75]);
    });

    it("should add up over more than one press, in both directions", () => {
      const f = setup({ step: 5 });
      fireEvent.click(f.step("Increase by 5"));
      fireEvent.click(f.step("Increase by 5"));
      fireEvent.click(f.step("Decrease by 5"));
      expect(f.input.value).toBe("75");
    });

    it("should drop binary float error", () => {
      const f = setup({ step: 0.1, target: 0.2 });
      fireEvent.click(f.step("Increase by 0.1"));
      expect(f.input.value).toBe("0.3");
    });

    it("should keep every digit of a large integer", () => {
      const f = setup({ step: 1, target: 1234567890123 });
      fireEvent.click(f.step("Increase by 1"));
      expect(f.input.value).toBe("1234567890124");
    });

    const expectDimmed = (f: ReturnType<typeof setup>, dimmed: boolean): void => {
      for (const name of ["Decrease by 5", "Increase by 5"])
        expect(f.step(name).getAttribute("aria-disabled") === "true").toBe(dimmed);
    };

    it("should take no press while a typed value waits", () => {
      const f = setup({ step: 5 });
      expectDimmed(f, false);
      f.type("80");
      expectDimmed(f, true);
      fireEvent.keyDown(f.input, { key: "Enter" });
      expectDimmed(f, true);
      fireEvent.click(f.step("Increase by 5"));
      expect(f.input.value).toBe("80");
      fireEvent.mouseDown(f.set());
      f.click();
      expectDimmed(f, false);
    });

    it("should take no press while the field is disabled", () => {
      expectDimmed(setup({ step: 5, disabled: true }), true);
    });

    it("should take no press while no value is known", () => {
      expectDimmed(setup({ step: 5, target: null }), true);
    });
  });
});
