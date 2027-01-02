// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Input } from "@/input";
import { Shortcut } from "@/shortcut";
import { renderThemed, treatment } from "@/styletest";
import { Tooltip } from "@/tooltip";

const at = (ts: TimeStamp): string => String(ts.valueOf());

const local = (...args: [number, number, number, number, number]): string =>
  at(new TimeStamp(new Date(...args)));

const after = (value: string, span: TimeSpan): string =>
  at(new TimeStamp(BigInt(value)).add(span));

const VALUE = local(2026, 7, 23, 14, 5);

const open = (container: HTMLElement): HTMLInputElement => {
  const trigger = container.querySelector(".lyra-time-editor__trigger");
  if (trigger == null) throw new Error("no time editor trigger");
  fireEvent.click(trigger);
  return screen.getByRole<HTMLInputElement>("textbox");
};

const type = (field: HTMLInputElement, text: string): void => {
  fireEvent.change(field, { target: { value: text } });
};

describe("Input.DateTime", () => {
  it("should open the editor on the value in a fixed local layout", () => {
    const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
    expect(open(container).value).toBe("2026-08-23 14:05:00");
  });

  it("should forward unlisted props to the trigger", () => {
    const { container } = render(
      <Input.DateTime value={VALUE} onChange={vi.fn()} aria-label="Start" disabled />,
    );
    const trigger = container.querySelector(".lyra-time-editor__trigger");
    expect(trigger?.getAttribute("aria-label")).toBe("Start");
    expect(trigger?.getAttribute("aria-disabled")).toBe("true");
  });

  describe("tooltip", () => {
    const hover = async (item: Omit<Input.ItemProps, "children">) => {
      const { container } = await renderThemed(
        <div style={{ padding: 200 }}>
          <Input.Item label="Expiry" {...item}>
            <Input.DateTime value={VALUE} onChange={vi.fn()} />
          </Input.Item>
        </div>,
      );
      const trigger = container.querySelector(".lyra-time-editor__trigger");
      if (trigger == null) throw new Error("no time editor trigger");
      fireEvent.pointerOver(trigger, { pointerType: "mouse" });
      const tooltip = await screen.findByRole("tooltip");
      return {
        tooltip: tooltip.getBoundingClientRect(),
        trigger: trigger.getBoundingClientRect(),
      };
    };

    it("should open above a field with help text under it", async () => {
      const { tooltip, trigger } = await hover({
        status: "error",
        helpText: "Must be in the future",
      });
      expect(tooltip.bottom).toBeLessThanOrEqual(trigger.top);
    });

    it.each<[string, Omit<Input.ItemProps, "children">]>([
      ["no help text", {}],
      ["empty help text", { helpText: "", padHelpText: true }],
      [
        "its error in the tooltip",
        { status: "error", helpText: "Must be in the future", showHelpText: false },
      ],
    ])("should open below a field with %s", async (_, item) => {
      const { tooltip, trigger } = await hover(item);
      expect(tooltip.top).toBeGreaterThanOrEqual(trigger.bottom);
    });
  });

  it("should commit a typed instant on Enter", () => {
    const onChange = vi.fn();
    const { container } = render(<Input.DateTime value={VALUE} onChange={onChange} />);
    const field = open(container);
    type(field, "2026-08-23 15:30");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(local(2026, 7, 23, 15, 30));
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("should discard an edit on Escape", () => {
    const onChange = vi.fn();
    const { container } = render(<Input.DateTime value={VALUE} onChange={onChange} />);
    const field = open(container);
    type(field, "2026-08-23 15:30");
    fireEvent.keyDown(field, { key: "Escape" });
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("should discard an edit on Escape when triggers are listening", () => {
    const onChange = vi.fn();
    const { container } = render(
      <Shortcut.Provider>
        <Input.DateTime value={VALUE} onChange={onChange} />
      </Shortcut.Provider>,
    );
    const field = open(container);
    type(field, "2026-08-23 15:30");
    fireEvent.keyDown(field, { key: "Escape", code: "Escape" });
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("should commit an edit when the trigger closes the editor", () => {
    const onChange = vi.fn();
    const { container } = render(<Input.DateTime value={VALUE} onChange={onChange} />);
    const field = open(container);
    type(field, "2026-08-23 15:30");
    fireEvent.click(container.querySelector(".lyra-time-editor__trigger") as Element);
    expect(onChange).toHaveBeenCalledWith(local(2026, 7, 23, 15, 30));
  });

  it("should not commit an unedited value with nanosecond detail", () => {
    const onChange = vi.fn();
    const { container } = render(
      <Input.DateTime
        value={after(VALUE, TimeSpan.nanoseconds(513))}
        onChange={onChange}
      />,
    );
    fireEvent.keyDown(open(container), { key: "Enter" });
    expect(onChange).not.toHaveBeenCalled();
  });

  it("should nudge the unit under the caret with the arrow keys", () => {
    const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
    const field = open(container);
    field.setSelectionRange(12, 12);
    fireEvent.keyDown(field, { key: "ArrowUp" });
    expect(field.value).toBe("2026-08-23 15:05:00");
  });

  it("should walk the readings of a phrase with the arrow keys", () => {
    vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
    try {
      vi.setSystemTime(new Date(2026, 7, 23, 14, 5));
      const onChange = vi.fn();
      const { container } = render(
        <Input.DateTime value={VALUE} onChange={onChange} />,
      );
      const field = open(container);
      type(field, "2h");
      fireEvent.keyDown(field, { key: "ArrowDown" });
      fireEvent.keyDown(field, { key: "Enter" });
      // The second reading of a bare duration is that long ago.
      expect(onChange).toHaveBeenCalledWith(local(2026, 7, 23, 12, 5));
    } finally {
      vi.useRealTimers();
    }
  });

  it("should read a bare duration from the other end of the range first", () => {
    const onChange = vi.fn();
    const end = local(2026, 7, 23, 18, 0);
    const { container } = render(
      <Input.DateTime
        value={VALUE}
        onChange={onChange}
        bound="start"
        anchors={{ end }}
      />,
    );
    const field = open(container);
    type(field, "2h");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(after(end, TimeSpan.hours(-2)));
  });

  it("should say when a typed date does not exist", () => {
    const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
    type(open(container), "2026-02-31");
    expect(screen.getByText("Not a time")).toBeTruthy();
  });

  it("should commit an edit made after a reading was clicked", () => {
    const onChange = vi.fn();
    const { container } = render(<Input.DateTime value={VALUE} onChange={onChange} />);
    type(open(container), "2026-08-23 15:30");
    fireEvent.click(screen.getByText(/^local time/));
    expect(onChange).toHaveBeenCalledTimes(1);
    const field = open(container);
    type(field, "2026-08-23 16:45");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenLastCalledWith(local(2026, 7, 23, 16, 45));
  });

  it("should commit an action and close", () => {
    const onChange = vi.fn();
    const parent = { start: local(2026, 7, 20, 9, 0), end: local(2026, 7, 21, 9, 0) };
    const { container } = render(
      <Input.DateTime value={VALUE} onChange={onChange} anchors={{ parent }} />,
    );
    open(container);
    fireEvent.click(screen.getByText("Parent start"));
    expect(onChange).toHaveBeenCalledWith(parent.start);
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("should give the effect the value of the highlighted reading", () => {
    const { container } = render(
      <Input.DateTime
        value={VALUE}
        onChange={vi.fn()}
        effect={({ candidate }) => <span data-testid="effect">{candidate}</span>}
      />,
    );
    type(open(container), "2026-08-23 15:30");
    expect(screen.getByTestId("effect").textContent).toBe(local(2026, 7, 23, 15, 30));
  });

  it("should give the effect the value of a hovered action", () => {
    const parent = { start: local(2026, 7, 20, 9, 0), end: local(2026, 7, 21, 9, 0) };
    const { container } = render(
      <Input.DateTime
        value={VALUE}
        onChange={vi.fn()}
        anchors={{ parent }}
        effect={({ candidate }) => <span data-testid="effect">{candidate}</span>}
      />,
    );
    open(container);
    fireEvent.mouseEnter(screen.getByRole("menuitem", { name: "Parent end" }));
    expect(screen.getByTestId("effect").textContent).toBe(parent.end);
  });

  it("should give the effect the value of a focused action until it loses focus", () => {
    const parent = { start: local(2026, 7, 20, 9, 0), end: local(2026, 7, 21, 9, 0) };
    const { container } = render(
      <Input.DateTime
        value={VALUE}
        onChange={vi.fn()}
        anchors={{ parent }}
        effect={({ candidate }) => <span data-testid="effect">{candidate}</span>}
      />,
    );
    open(container);
    const effect = (): string | null | undefined =>
      screen.queryByTestId("effect")?.textContent;
    const initial = effect();
    const action = screen.getByRole("menuitem", { name: "Parent end" });
    fireEvent.focus(action);
    expect(effect()).toBe(parent.end);
    fireEvent.blur(action);
    expect(effect()).toBe(initial);
    fireEvent.mouseEnter(action);
    expect(effect()).toBe(parent.end);
    fireEvent.mouseLeave(action);
    expect(effect()).toBe(initial);
  });

  it("should highlight a reading the pointer enters", () => {
    vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
    try {
      vi.setSystemTime(new Date(2026, 7, 23, 14, 5));
      const onChange = vi.fn();
      const { container } = render(
        <Input.DateTime value={VALUE} onChange={onChange} />,
      );
      const field = open(container);
      type(field, "2h");
      const readings = screen
        .getAllByRole("menuitem")
        .filter((item) => item.classList.contains("lyra-time-editor__suggestion"));
      fireEvent.mouseEnter(readings[1]);
      expect(readings[1].classList.contains("lyra--selected")).toBe(true);
      fireEvent.keyDown(field, { key: "Enter" });
      expect(onChange).toHaveBeenCalledWith(local(2026, 7, 23, 12, 5));
    } finally {
      vi.useRealTimers();
    }
  });

  it("should show a reading anchored on a form value to its last digit", () => {
    const end = after(VALUE, TimeSpan.milliseconds(703));
    const { container } = render(
      <Input.DateTime
        value={VALUE}
        onChange={vi.fn()}
        bound="start"
        anchors={{ end }}
      />,
    );
    type(open(container), "2h");
    const [first] = screen.getAllByRole("menuitem");
    expect(first.textContent).toContain("12:05:00.703");
    expect(first.textContent).not.toMatch(/\.\d{3} \d{3}/);
  });

  it("should measure a reading's offset from the moment the editor opens", () => {
    vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
    try {
      vi.setSystemTime(new Date(2026, 7, 23, 14, 5));
      const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
      vi.setSystemTime(new Date(2026, 7, 23, 15, 5));
      open(container);
      expect(screen.getByText("local time · 1h ago")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("should name the day again once midnight passes", () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date(2026, 7, 23, 23, 59, 30));
      const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
      const day = () => container.querySelector(".lyra-datetime__day")?.textContent;
      expect(day()).toBe("Today");
      act(() => {
        vi.advanceTimersByTime(TimeSpan.seconds(30).milliseconds);
      });
      expect(day()).toBe("Yesterday");
    } finally {
      vi.useRealTimers();
    }
  });

  it("should leave out a hint that only repeats its action's label", () => {
    const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
    open(container);
    expect(screen.getByRole("menuitem", { name: "Now" }).textContent).toBe("Now");
  });

  it("should draw an action hint in the text font", async () => {
    const parent = { start: local(2026, 7, 20, 9, 0), end: local(2026, 7, 21, 9, 0) };
    const { container } = await renderThemed(
      <Input.DateTime value={VALUE} onChange={vi.fn()} anchors={{ parent }} />,
    );
    open(container);
    expect(treatment(screen.getByText("T+0"))).toBe("prose");
  });

  it("should draw the value and its readings with tabular digits", async () => {
    const { container } = await renderThemed(
      <Input.DateTime value={VALUE} onChange={vi.fn()} />,
    );
    const trigger = container.querySelector(".lyra-time-editor__trigger");
    if (trigger == null) throw new Error("no time editor trigger");
    expect(treatment(trigger)).toBe("numeric");
    type(open(container), "2h");
    const reading = document.querySelector(".lyra-time-editor__suggestion");
    if (reading == null) throw new Error("no reading");
    expect(treatment(reading)).toBe("numeric");
  });

  describe("readings", () => {
    const NOW = new TimeStamp(new Date(2026, 7, 23, 14, 5));
    const START = NOW.sub(TimeSpan.hours(1));
    const PARENT = NOW.sub(TimeSpan.days(1));
    const anchors = {
      start: at(START),
      parent: { start: at(PARENT), end: at(NOW.add(TimeSpan.days(1))) },
    };

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
      vi.setSystemTime(NOW.date());
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    interface EditProps extends Partial<Input.DateTimeProps> {
      steps?: number;
    }

    // Types text into a fresh input and returns its readings and what Enter commits.
    const edit = (
      text: string,
      { steps = 0, ...props }: EditProps = {},
    ): { readings: string[]; committed?: string } => {
      const onChange = vi.fn();
      // The value differs from every reading, so Enter always commits one.
      const { container } = render(
        <Input.DateTime
          value={local(2000, 0, 1, 0, 0)}
          onChange={onChange}
          {...props}
        />,
      );
      const field = open(container);
      type(field, text);
      const readings = Array.from(
        container.ownerDocument.querySelectorAll(
          ".lyra-time-editor__suggestion .lyra-time-editor__detail",
        ),
        (detail) => (detail.textContent ?? "").split(" · ")[0],
      );
      for (let i = 0; i < steps; i++) fireEvent.keyDown(field, { key: "ArrowDown" });
      fireEvent.keyDown(field, { key: "Enter" });
      const committed = onChange.mock.calls[0]?.[0] as string | undefined;
      cleanup();
      return { readings, committed };
    };

    it("should resolve anchor words", () => {
      expect(edit("now", { anchors }).committed).toBe(at(NOW));
      expect(edit("START", { anchors }).committed).toBe(at(START));
    });

    it("should lead with an anchor offset by a signed duration", () => {
      const before = edit("now - 5m", { anchors });
      expect(before.readings[0]).toBe("5min before now");
      expect(before.committed).toBe(at(NOW.sub(TimeSpan.minutes(5))));
      const after = edit("T+3.2s", { anchors });
      expect(after.readings[0]).toBe("3s 200ms after the parent start");
      expect(after.committed).toBe(at(PARENT.add(TimeSpan.milliseconds(3200))));
      expect(edit("T", { anchors }).readings[0]).toBe("the parent start");
    });

    it("should say how the expression was read", () => {
      const kinds: [string, string][] = [
        ["now", "now"],
        ["1756000000", "Unix seconds"],
        ["1756000000000", "Unix milliseconds"],
        ["1756000000000000000", "Unix nanoseconds"],
        ["2026-08-23T14:05:00Z", "ISO 8601"],
        ["2026-08-23 14:05:00Z", "ISO 8601"],
        ["2026-08-23 16:05+02:00", "ISO 8601"],
        ["14:05", "today"],
        ["14:05:00.250 137", "today"],
        ["2026-08-23", "local time"],
        ["2026-08-23 14:05", "local time"],
      ];
      for (const [text, reading] of kinds)
        expect(edit(text).readings[0], text).toBe(reading);
    });

    it("should not read an anchor the input does not have", () => {
      expect(edit("T+1s").readings).toEqual([]);
      expect(edit("end").readings).toEqual([]);
    });

    it("should parse a local date-time with sub-millisecond digits", () => {
      const expected = new TimeStamp(new Date(2026, 7, 23, 14, 5, 0, 250)).add(
        TimeSpan.microseconds(137),
      );
      expect(edit("2026-08-23 14:05:00.250137").committed).toBe(at(expected));
    });

    it("should parse a date alone as local midnight", () => {
      expect(edit("2026-08-23").committed).toBe(local(2026, 7, 23, 0, 0));
    });

    it("should parse a time of day as today", () => {
      expect(edit("2:05 pm").committed).toBe(at(NOW));
      expect(edit("23:59:59").committed).toBe(
        at(new TimeStamp(new Date(2026, 7, 23, 23, 59, 59))),
      );
    });

    it("should parse an ISO string with a zone", () => {
      const expected = new TimeStamp(new Date(Date.UTC(2026, 7, 23, 14, 5, 0, 250)));
      expect(edit("2026-08-23T14:05:00.250Z").committed).toBe(at(expected));
    });

    it("should read an epoch in the one unit that lands near the present", () => {
      const ns = NOW.valueOf();
      const units: [string, bigint][] = [
        ["seconds", 1000000000n],
        ["milliseconds", 1000000n],
        ["microseconds", 1000n],
        ["nanoseconds", 1n],
      ];
      for (const [unit, size] of units) {
        const { readings, committed } = edit((ns / size).toString());
        expect(readings, unit).toEqual([`Unix ${unit}`]);
        expect(committed, unit).toBe(at(NOW));
      }
    });

    it("should read a 9-digit epoch as seconds", () => {
      expect(edit("999999999").readings[0]).toBe("Unix seconds");
    });

    it("should read an epoch that no unit places near the present as nanoseconds", () => {
      const { readings, committed } = edit("86400000000000");
      expect(readings[0]).toBe("Unix nanoseconds");
      expect(committed).toBe(at(new TimeStamp(TimeSpan.DAY)));
    });

    it("should read nothing in an epoch that no timestamp holds", () => {
      expect(edit("9223372036854775808").readings).toEqual([]);
      expect(edit("9999999999999999999").readings).toEqual([]);
    });

    it("should read nothing in a time that no timestamp holds", () => {
      for (const text of [
        "9999-01-01",
        "9999-01-01 14:00",
        "dec 1 9999",
        "99999999 days",
        "+99999999 days",
      ])
        expect(edit(text).readings, text).toEqual([]);
    });

    it("should commit a typed epoch to the nanosecond", () => {
      expect(edit("86400000001600").committed).toBe("86400000001600");
    });

    it("should read nothing in nonsense", () => {
      expect(edit("yesterday-ish").readings).toEqual([]);
      expect(edit("purple").readings).toEqual([]);
    });

    it("should reject dates and times that do not exist", () => {
      const missing = [
        "2026-02-31",
        "2026-02-29 10:00",
        "2026-13-01",
        "25:00",
        "12:99",
        "12:30:60",
        "13:00 pm",
        "0:30 am",
      ];
      for (const text of missing) expect(edit(text).readings, text).toEqual([]);
    });

    it("should place a bare time on the other end's day for an end cell", () => {
      const props: EditProps = {
        anchors: { start: local(2026, 7, 20, 9, 0) },
        bound: "end",
      };
      const { readings } = edit("11:30", props);
      expect(readings.slice(0, 2)).toEqual(["today", "on the day of the start"]);
      expect(edit("11:30", { ...props, steps: 1 }).committed).toBe(
        local(2026, 7, 20, 11, 30),
      );
    });

    it("should read a bare duration relative to the range", () => {
      const start = local(2026, 7, 20, 9, 0);
      const { readings, committed } = edit("2h", { anchors: { start }, bound: "end" });
      expect(readings[0]).toBe("2h after the start");
      expect(committed).toBe(after(start, TimeSpan.hours(2)));
      expect(readings).toContain("2h from now");
    });

    it("should read a bare duration before the end for a start cell", () => {
      const end = local(2026, 7, 24, 9, 0);
      const { readings, committed } = edit("2h", { anchors: { end }, bound: "start" });
      expect(readings[0]).toBe("2h before the end");
      expect(committed).toBe(after(end, TimeSpan.hours(-2)));
    });

    it("should read a duration in words relative to the range", () => {
      const start = local(2026, 7, 20, 9, 0);
      const end = local(2026, 7, 24, 9, 0);
      const toEnd = edit("for two hours", { anchors: { start }, bound: "end" });
      expect(toEnd.readings).toEqual(["2h after the start", "2h from now"]);
      const toStart = edit("for two hours", { anchors: { end }, bound: "start" });
      expect(toStart.readings).toEqual(["2h before the end", "2h from now"]);
    });

    it("should shift the other end by a signed duration", () => {
      const start = local(2026, 7, 20, 9, 0);
      const { readings } = edit("+30s", { anchors: { start }, bound: "end" });
      expect(readings).toContain("30s after the start");
      expect(readings).toContain("30s after now");
    });

    it("should shift the current value by a signed duration", () => {
      const { readings, committed } = edit("+30s", { value: at(START) });
      expect(readings[0]).toBe("30s after the current value");
      expect(committed).toBe(at(START.add(TimeSpan.seconds(30))));
    });

    it("should read natural language", () => {
      expect(edit("tomorrow at 3pm").committed).toBe(local(2026, 7, 24, 15, 0));
      expect(edit("5m ago").committed).toBe(at(NOW.sub(TimeSpan.minutes(5))));
    });

    it("should offer the end of a whole day to an end cell", () => {
      const { readings } = edit("tomorrow", { bound: "end" });
      expect(readings.slice(0, 2)).toEqual(["start of tomorrow", "end of tomorrow"]);
    });
  });

  describe("nudge", () => {
    const nudge = (text: string, caret: number, key: string, shiftKey = false) => {
      const { container } = render(<Input.DateTime value={VALUE} onChange={vi.fn()} />);
      const field = open(container);
      type(field, text);
      field.setSelectionRange(caret, caret);
      fireEvent.keyDown(field, { key, shiftKey });
      const { value } = field;
      cleanup();
      return value;
    };

    it("should step the unit under the caret", () => {
      const text = "2026-08-23 14:05:00.250 137 004";
      const nudged: [number, string][] = [
        [0, "2027-08-23 14:05:00.250 137 004"],
        [4, "2027-08-23 14:05:00.250 137 004"],
        [6, "2026-09-23 14:05:00.250 137 004"],
        [9, "2026-08-24 14:05:00.250 137 004"],
        [12, "2026-08-23 15:05:00.250 137 004"],
        [15, "2026-08-23 14:06:00.250 137 004"],
        [19, "2026-08-23 14:05:01.250 137 004"],
        [21, "2026-08-23 14:05:00.251 137 004"],
        [25, "2026-08-23 14:05:00.250 138 004"],
        [30, "2026-08-23 14:05:00.250 137 005"],
      ];
      for (const [caret, expected] of nudged)
        expect(nudge(text, caret, "ArrowUp"), `caret ${caret}`).toBe(expected);
    });

    it("should step ten units with Shift", () => {
      expect(nudge("2026-08-23 14:05:00.250", 21, "ArrowDown", true)).toBe(
        "2026-08-23 14:05:00.240",
      );
    });

    it("should step months and years on the local calendar", () => {
      const text = "2026-08-23 14:05:00.000 137";
      expect(nudge(text, 6, "ArrowUp")).toBe("2026-09-23 14:05:00.000 137");
      expect(nudge(text, 0, "ArrowDown")).toBe("2025-08-23 14:05:00.000 137");
    });

    it("should hold a month step to the last day of a shorter month", () => {
      expect(nudge("2026-01-31 14:05:00", 6, "ArrowUp")).toBe("2026-02-28 14:05:00");
      expect(nudge("2026-03-31 14:05:00", 6, "ArrowDown")).toBe("2026-02-28 14:05:00");
      expect(nudge("2026-10-31 14:05:00", 6, "ArrowUp", true)).toBe(
        "2027-08-31 14:05:00",
      );
    });

    it("should hold a year step from February 29 to February 28", () => {
      expect(nudge("2028-02-29 14:05:00", 0, "ArrowUp")).toBe("2029-02-28 14:05:00");
    });
  });

  it("should stay open on Enter when the text is not a time", () => {
    const onChange = vi.fn();
    const { container } = render(<Input.DateTime value={VALUE} onChange={onChange} />);
    const field = open(container);
    type(field, "whenever 3pm-ish");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(screen.getByRole("textbox")).toBe(field);
    expect(onChange).not.toHaveBeenCalled();
  });

  describe("check", () => {
    const parent = { start: local(2026, 7, 20, 9, 0), end: local(2026, 7, 21, 9, 0) };
    const check = (to: TimeStamp): string | null =>
      to.before(new TimeStamp(parent.end)) ? "Too early" : null;

    it("should show why a time fails and not commit it", () => {
      const onChange = vi.fn();
      const { container } = render(
        <Input.DateTime value={VALUE} onChange={onChange} check={check} />,
      );
      const field = open(container);
      type(field, "2026-08-20 09:00");
      fireEvent.keyDown(field, { key: "Enter" });
      expect(screen.getByText("Too early")).toBeTruthy();
      expect(onChange).not.toHaveBeenCalled();
    });

    it("should drop the readings of a phrase that fail", () => {
      vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
      try {
        vi.setSystemTime(new Date(2026, 9, 4, 14, 5));
        const onChange = vi.fn();
        const start = TimeStamp.now();
        const { container } = render(
          <Input.DateTime
            value={VALUE}
            onChange={onChange}
            bound="end"
            check={(to) => (to.before(start) ? "Too early" : null)}
          />,
        );
        const field = open(container);
        type(field, "yesterday");
        fireEvent.keyDown(field, { key: "Enter" });
        expect(screen.getByText("Too early")).toBeTruthy();
        expect(onChange).not.toHaveBeenCalled();
        type(field, "tomorrow");
        fireEvent.keyDown(field, { key: "Enter" });
        expect(onChange).toHaveBeenCalledTimes(1);
      } finally {
        vi.useRealTimers();
      }
    });

    it("should disable only the actions that fail, and say why", async () => {
      const onChange = vi.fn();
      const { container } = render(
        <Tooltip.Config delay={TimeSpan.milliseconds(1)}>
          <Input.DateTime
            value={VALUE}
            onChange={onChange}
            anchors={{ parent }}
            check={check}
          />
        </Tooltip.Config>,
      );
      open(container);
      const start = screen.getByRole("menuitem", { name: /^Parent start/ });
      const end = screen.getByRole("menuitem", { name: /^Parent end/ });
      expect(start.getAttribute("aria-disabled")).toBe("true");
      expect(end.getAttribute("aria-disabled")).not.toBe("true");
      fireEvent.pointerOver(start, { pointerType: "mouse" });
      expect((await screen.findByRole("tooltip")).textContent).toBe("Too early");
      fireEvent.click(start);
      expect(onChange).not.toHaveBeenCalled();
      fireEvent.click(end);
      expect(onChange).toHaveBeenCalledWith(parent.end);
    });

    it("should not give the effect the value of an action that fails", () => {
      const { container } = render(
        <Input.DateTime
          value={VALUE}
          onChange={vi.fn()}
          anchors={{ parent }}
          check={check}
          effect={({ candidate }) => <span data-testid="effect">{candidate}</span>}
        />,
      );
      open(container);
      const effect = (): string | null | undefined =>
        screen.queryByTestId("effect")?.textContent;
      const initial = effect();
      const start = screen.getByRole("menuitem", { name: /^Parent start/ });
      fireEvent.mouseEnter(start);
      expect(effect()).toBe(initial);
      fireEvent.focus(start);
      expect(effect()).toBe(initial);
      fireEvent.mouseEnter(screen.getByRole("menuitem", { name: /^Parent end/ }));
      expect(effect()).toBe(parent.end);
    });

    it("should check an action again when it is clicked", () => {
      const onChange = vi.fn();
      let refusal: string | null = null;
      const { container } = render(
        <Input.DateTime value={VALUE} onChange={onChange} check={() => refusal} />,
      );
      open(container);
      refusal = "Too late";
      fireEvent.click(screen.getByText("Now"));
      expect(onChange).not.toHaveBeenCalled();
    });
  });

  it("should commit the empty value when the field is cleared", () => {
    const onChange = vi.fn();
    const empty = at(TimeStamp.MAX);
    const { container } = render(
      <Input.DateTime value={VALUE} onChange={onChange} emptyValue={empty} />,
    );
    const field = open(container);
    type(field, "");
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith(empty);
  });

  it("should show a value later than the empty value", () => {
    render(
      <Input.DateTime
        value={VALUE}
        onChange={vi.fn()}
        emptyValue={local(2000, 0, 1, 0, 0)}
        placeholder="Set a time"
      />,
    );
    expect(screen.queryByText("Set a time")).toBeNull();
  });

  describe("whole days", () => {
    const utcDay = (...args: [number, number, number]): string =>
      at(new TimeStamp(new Date(Date.UTC(...args))));
    const DAY = utcDay(2026, 7, 23);

    it("should show and open on the day alone", () => {
      const { container } = render(
        <Input.DateTime value={DAY} onChange={vi.fn()} resolution={TimeSpan.DAY} />,
      );
      expect(container.textContent).not.toContain("00:00");
      expect(open(container).value).toBe("2026-08-23");
    });

    it("should take a crude resolution", () => {
      const day = Number(TimeSpan.DAY.valueOf());
      const { container } = render(
        <Input.DateTime value={DAY} onChange={vi.fn()} resolution={day} />,
      );
      expect(container.textContent).not.toContain("00:00");
    });

    it("should show the year of a day of this year", () => {
      vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
      try {
        vi.setSystemTime(new Date(2026, 7, 23, 14, 5));
        const { container } = render(
          <Input.DateTime value={DAY} onChange={vi.fn()} resolution={TimeSpan.DAY} />,
        );
        expect(container.textContent).toContain("2026");
      } finally {
        vi.useRealTimers();
      }
    });

    it("should commit midnight UTC of the day of a typed instant", () => {
      const onChange = vi.fn();
      const { container } = render(
        <Input.DateTime value={DAY} onChange={onChange} resolution={TimeSpan.DAY} />,
      );
      const field = open(container);
      type(field, "2026-12-01 15:30");
      fireEvent.keyDown(field, { key: "Enter" });
      expect(onChange).toHaveBeenCalledWith(utcDay(2026, 11, 1));
    });

    it("should commit midnight UTC of today", () => {
      vi.useFakeTimers({ toFake: ["Date", "Temporal"] });
      try {
        vi.setSystemTime(new Date(2026, 9, 4, 14, 5));
        const onChange = vi.fn();
        const { container } = render(
          <Input.DateTime value={DAY} onChange={onChange} resolution={TimeSpan.DAY} />,
        );
        open(container);
        fireEvent.click(screen.getByText("Today"));
        expect(onChange).toHaveBeenCalledWith(utcDay(2026, 9, 4));
      } finally {
        vi.useRealTimers();
      }
    });

    it("should list each day once", () => {
      const { container } = render(
        <Input.DateTime value={DAY} onChange={vi.fn()} resolution={TimeSpan.DAY} />,
      );
      const field = open(container);
      type(field, "1 minute");
      const days = screen
        .getAllByRole("menuitem")
        .filter((item) => item.classList.contains("lyra-time-editor__suggestion"))
        .map((item) => item.textContent);
      expect(days.length).toBeGreaterThan(0);
      expect(new Set(days).size).toBe(days.length);
    });
  });
});
