// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { preloadMath, settleMath } from "@synnaxlabs/lyra/testutil";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Command } from "@/vis/command";

const setup = (compact: boolean, onClickDelay?: number) => {
  const sent: number[] = [];
  const ui = (value: number) => (
    <Command.NumberField
      value={value}
      onSend={(v) => void sent.push(v)}
      compact={compact}
      onClickDelay={onClickDelay}
    />
  );
  const { container, rerender } = render(ui(70));
  const input = screen.getByRole<HTMLInputElement>("textbox");
  const set = () => screen.getByText("Set");
  return {
    sent,
    input,
    set,
    dirty: () => container.querySelector(".pluto--dirty") != null,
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

describe.each([
  ["compact", true],
  ["full", false],
])("Command.NumberField, %s", (_, compact) => {
  preloadMath();
  it.each(["80 psi", "1,000", "abc"])(
    "should send nothing for the text %s, which is no number",
    async (text) => {
      const f = setup(compact);
      f.typeAndPress(text);
      await settleMath();
      expect(f.input.value).toBe("70");
      f.click();
      expect(f.sent).toEqual([]);
    },
  );

  it("should not send a staged number for later text that is no number", async () => {
    const f = setup(compact);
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
    const f = setup(compact);
    f.typeAndPress("");
    f.click();
    expect(f.sent).toEqual([]);
  });

  it("should send nothing while a typed expression evaluates", async () => {
    const f = setup(compact);
    f.typeAndPress("2 * 40");
    f.click();
    expect(f.sent).toEqual([]);
    await settleMath();
    expect(f.input.value).toBe("80");
    f.click();
    expect(f.sent).toEqual([80]);
  });

  it("should send no value that another writer commands during the press", () => {
    const f = setup(compact);
    f.typeAndPress("70");
    f.report(75);
    f.click();
    expect(f.sent).toEqual([]);
  });

  it("should send a typed number that another writer's command does not match", () => {
    const f = setup(compact);
    f.typeAndPress("80");
    f.report(75);
    f.click();
    expect(f.sent).toEqual([80]);
  });
});

describe("Command.NumberField", () => {
  it("should mark a repeat of the last value as an edit in a compact field", () => {
    const f = setup(true);
    expect(f.dirty()).toBe(false);
    f.typeAndPress("70");
    expect(f.dirty()).toBe(true);
    f.click();
    expect(f.sent).toEqual([70]);
    expect(f.dirty()).toBe(false);
  });

  describe("full field", () => {
    beforeEach(() => vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }));
    afterEach(() => vi.useRealTimers());

    it("should send no new value when a hold leaves the button", () => {
      const f = setup(false, 500);
      fireEvent.mouseDown(f.set());
      fireEvent.mouseLeave(f.set());
      f.report(75);
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(f.sent).toEqual([]);
    });
  });

  it("should send from the keyboard after a press that left the button", () => {
    const f = setup(false);
    fireEvent.mouseDown(f.set());
    fireEvent.mouseLeave(f.set());
    fireEvent.mouseUp(document);
    f.report(75);
    fireEvent.keyDown(f.set(), { key: "Enter" });
    f.click();
    expect(f.sent).toEqual([75]);
  });
});
