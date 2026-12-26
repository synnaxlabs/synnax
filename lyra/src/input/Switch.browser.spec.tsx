// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act, fireEvent } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";

import { CSS } from "@/css";
import { Input } from "@/input";
import { renderThemed } from "@/styletest";

describe("Input.Switch", () => {
  const setup = async (props: Partial<Input.SwitchProps> = {}) => {
    const onChange = vi.fn();
    const element = (next: Partial<Input.SwitchProps> = {}) => (
      <Input.Switch value={false} onChange={onChange} {...props} {...next} />
    );
    const { container, getByRole, rerender } = await renderThemed(element());
    const input = getByRole("checkbox").element() as HTMLInputElement;
    const indicator = container.querySelector(
      `.${CSS.BE("input", "switch", "indicator")}`,
    );
    if (indicator == null) throw new Error("the switch has no indicator");
    return {
      input,
      onChange,
      update: async (next: Partial<Input.SwitchProps>) => await rerender(element(next)),
      /** How far the knob is from its off side, in px. */
      travel: () =>
        new DOMMatrixReadOnly(getComputedStyle(indicator, "::before").transform).m41,
    };
  };

  it("should rest its knob in the middle while its value is not known", async () => {
    const s = await setup({ value: true });
    const on = s.travel();
    expect(on).toBeGreaterThan(0);
    await s.update({ value: false });
    expect(s.travel()).toBe(0);
    for (const value of [true, false]) {
      await s.update({ value, indeterminate: true });
      expect(s.input.indeterminate).toBe(true);
      expect(s.travel()).toBeCloseTo(on / 2, 1);
    }
    await s.update({ value: true, indeterminate: false });
    expect(s.input.indeterminate).toBe(false);
    expect(s.travel()).toBe(on);
  });

  it("should read as unknown again after a click that changes nothing", async () => {
    const s = await setup({ indeterminate: true });
    await userEvent.click(s.input);
    expect(s.onChange).toHaveBeenCalledOnce();
    await s.update({ indeterminate: true });
    expect(s.input.indeterminate).toBe(true);
  });

  describe("with a hold", () => {
    afterEach(() => vi.useRealTimers());

    const DELAY = TimeSpan.milliseconds(500);
    const press = (el: Element) => act(() => void fireEvent.mouseDown(el));
    const release = () => act(() => void fireEvent.mouseUp(document));
    const wait = (ms: number) => act(() => void vi.advanceTimersByTime(ms));

    it.each([true, false])(
      "should change from %s only after the hold",
      async (value) => {
        const s = await setup({ value, onClickDelay: DELAY });
        vi.useFakeTimers();
        press(s.input);
        wait(499);
        expect(s.onChange).not.toHaveBeenCalled();
        wait(1);
        expect(s.onChange).toHaveBeenCalledExactlyOnceWith(!value);
      },
    );

    it("should move its knob across while held, and back on a release", async () => {
      const s = await setup({ value: true });
      const on = s.travel();
      await s.update({ value: false, onClickDelay: DELAY });
      vi.useFakeTimers();
      press(s.input);
      expect(s.travel()).toBe(on);
      wait(499);
      release();
      expect(s.travel()).toBe(0);
      wait(1000);
      expect(s.onChange).not.toHaveBeenCalled();
    });

    it("should not change on a plain click", async () => {
      const s = await setup({ onClickDelay: DELAY });
      await userEvent.click(s.input);
      expect(s.onChange).not.toHaveBeenCalled();
      expect(s.input.checked).toBe(false);
    });

    it("should not change while disabled", async () => {
      const s = await setup({ onClickDelay: DELAY, disabled: true });
      vi.useFakeTimers();
      press(s.input);
      wait(1000);
      expect(s.onChange).not.toHaveBeenCalled();
    });
  });
});
