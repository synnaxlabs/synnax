// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { type StringTimeRange, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { Ranger } from "@/ranger";

const EXACT = new Date(Date.UTC(2026, 0, 1));

const { DAY, HOUR, MILLISECOND, SECOND } = TimeSpan;
const { MAX } = TimeStamp;

const range = (start: TimeStamp, end: TimeStamp): StringTimeRange =>
  new TimeRange(start, end).string;

const triggers = (container: HTMLElement): NodeListOf<HTMLElement> =>
  container.querySelectorAll(".lyra-time-editor__trigger");

const startLabel = (): string =>
  screen.getByLabelText(/^Start, /).getAttribute("aria-label") ?? "";

describe("label resolution", () => {
  const fraction = MILLISECOND.mult(123).add(TimeSpan.microseconds(456));

  it("should read to the minute across days", () => {
    const now = TimeStamp.now();
    render(
      <Ranger.Timeline
        value={range(now.sub(DAY.mult(2)).add(fraction), now)}
        onChange={() => {}}
      />,
    );
    expect(startLabel()).not.toMatch(/\./);
  });

  it("should read to the millisecond across seconds", () => {
    // A label drops a fraction of zero, so a whole-second now keeps `fraction` in it.
    const now = TimeStamp.now().truncate(TimeSpan.SECOND);
    render(
      <Ranger.Timeline
        value={range(now.sub(SECOND.mult(15)).add(fraction), now)}
        onChange={() => {}}
      />,
    );
    expect(startLabel()).toMatch(/\.\d{3}$/);
  });

  it("should read to the microsecond across milliseconds", () => {
    // A whole-millisecond now keeps the microseconds of the start nonzero.
    const now = TimeStamp.now().truncate(TimeSpan.MILLISECOND);
    const start = now.sub(MILLISECOND.mult(3)).add(TimeSpan.microseconds(456));
    render(<Ranger.Timeline value={range(start, now)} onChange={() => {}} />);
    expect(startLabel()).toMatch(/\.\d{3} \d{3}$/);
  });
});

describe("Ranger.Timeline", () => {
  beforeAll(() => {
    Element.prototype.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
  });

  describe("preview", () => {
    it("should not open a timestamp editor", () => {
      const now = TimeStamp.now();
      const { container } = render(
        <Ranger.Timeline
          value={range(now.sub(HOUR.mult(2)), now.sub(HOUR))}
          onChange={() => {}}
          preview
        />,
      );
      fireEvent.click(triggers(container)[0]);
      expect(screen.queryByRole("textbox")).toBeNull();
    });

    it("should not open the stage menu", () => {
      const now = TimeStamp.now();
      render(
        <Ranger.Timeline
          value={range(now.sub(HOUR.mult(2)), now.sub(HOUR))}
          onChange={() => {}}
          preview
        />,
      );
      fireEvent.click(screen.getByText("Completed"));
      expect(screen.queryByText("Reopen")).toBeNull();
    });
  });

  it("should move to in progress when the planned start passes", () => {
    vi.useFakeTimers({ now: EXACT });
    try {
      const now = TimeStamp.now();
      render(
        <Ranger.Timeline
          value={range(now.add(MILLISECOND.mult(50)), now.add(HOUR))}
          onChange={() => {}}
        />,
      );
      expect(screen.getByText("To do")).toBeTruthy();
      act(() => {
        vi.advanceTimersByTime(50);
      });
      expect(screen.getByText("In progress")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("should move to completed when the planned end passes", () => {
    vi.useFakeTimers({ now: EXACT });
    try {
      const now = TimeStamp.now();
      render(
        <Ranger.Timeline
          value={range(now.sub(HOUR), now.add(MILLISECOND.mult(50)))}
          onChange={() => {}}
        />,
      );
      expect(screen.getByText("In progress")).toBeTruthy();
      act(() => {
        vi.advanceTimersByTime(50);
      });
      expect(screen.getByText("Completed")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("should read in progress at the planned start", () => {
    vi.useFakeTimers({ now: EXACT });
    try {
      const now = TimeStamp.now();
      render(<Ranger.Timeline value={range(now, now.add(HOUR))} onChange={() => {}} />);
      expect(screen.getByText("In progress")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("should read completed at the planned end", () => {
    vi.useFakeTimers({ now: EXACT });
    try {
      const now = TimeStamp.now();
      render(<Ranger.Timeline value={range(now.sub(HOUR), now)} onChange={() => {}} />);
      expect(screen.getByText("Completed")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("should never read an open range finer than the second", () => {
    const start = TimeStamp.now().sub(SECOND.mult(5)).add(MILLISECOND.mult(123));
    const { container } = render(
      <Ranger.Timeline value={range(start, MAX)} onChange={() => {}} />,
    );
    expect(triggers(container)[0].textContent).toMatch(/\d{2}:\d{2}(:\d{2})?$/);
  });

  it("should tick the elapsed clock by the second under a far end", () => {
    const now = TimeStamp.now();
    const { container } = render(
      <Ranger.Timeline
        value={range(now.sub(SECOND.mult(48)), now.add(DAY.mult(2)))}
        onChange={() => {}}
      />,
    );
    expect(container.querySelector(".lyra-timespan__label")?.textContent).toBe("48s");
  });

  it("should name each time cell by the end it holds", () => {
    const now = TimeStamp.now();
    render(<Ranger.Timeline value={range(now.sub(HOUR), MAX)} onChange={() => {}} />);
    // Within an hour of midnight the start reads "Yesterday" instead of "Today".
    expect(
      screen.getByRole("button", { name: /^Start, (?:Today|Yesterday) \d{2}:\d{2}/ }),
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "End, not set" })).toBeTruthy();
  });

  it("should name a cell by the new day once local midnight passes", () => {
    vi.useFakeTimers({ now: new Date(2026, 0, 1, 23, 59, 30) });
    try {
      const now = TimeStamp.now();
      render(
        <Ranger.Timeline
          value={range(now.sub(HOUR), now.add(DAY.mult(2)))}
          onChange={() => {}}
        />,
      );
      expect(startLabel()).toMatch(/^Start, Today/);
      act(() => {
        vi.advanceTimersByTime(60_000);
      });
      expect(startLabel()).toMatch(/^Start, Yesterday/);
    } finally {
      vi.useRealTimers();
    }
  });

  it("should read an open range to the minute once it runs for a day", () => {
    vi.useFakeTimers({ now: new Date(2026, 0, 1, 12, 0, 0) });
    try {
      const start = TimeStamp.now().sub(DAY).add(SECOND.mult(30));
      render(<Ranger.Timeline value={range(start, MAX)} onChange={() => {}} />);
      expect(startLabel()).toMatch(/\d{2}:\d{2}:\d{2}$/);
      act(() => {
        vi.advanceTimersByTime(60_000);
      });
      expect(startLabel()).toMatch(/ \d{2}:\d{2}$/);
    } finally {
      vi.useRealTimers();
    }
  });

  it("should not offer an end before a range is scheduled", () => {
    render(<Ranger.Timeline value={range(MAX, MAX)} onChange={() => {}} />);
    expect(screen.queryByText("Set an end time")).toBeNull();
  });

  describe("row order", () => {
    const precedes = (a: Element, b: Element): boolean =>
      (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0;
    const span = (container: HTMLElement): Element =>
      container.querySelector(".lyra-timespan") as Element;
    const dot = (container: HTMLElement): Element =>
      container.querySelector(".pluto-range-timeline__dot") as Element;

    it("should put the elapsed time before the end placeholder", () => {
      const now = TimeStamp.now();
      const { container } = render(
        <Ranger.Timeline value={range(now.sub(HOUR), MAX)} onChange={() => {}} />,
      );
      expect(precedes(dot(container), span(container))).toBe(true);
      expect(precedes(span(container), screen.getByText("Set an end time"))).toBe(true);
    });

    it("should put the elapsed time after a set end", () => {
      const now = TimeStamp.now();
      const { container } = render(
        <Ranger.Timeline
          value={range(now.sub(HOUR), now.add(HOUR))}
          onChange={() => {}}
        />,
      );
      const end = screen.getByRole("button", { name: /^End, / });
      expect(precedes(end, dot(container))).toBe(true);
      expect(precedes(dot(container), span(container))).toBe(true);
    });

    it("should read started, ended, then the duration once completed", () => {
      const now = TimeStamp.now();
      const { container } = render(
        <Ranger.Timeline
          value={range(now.sub(HOUR.mult(2)), now.sub(HOUR))}
          onChange={() => {}}
        />,
      );
      const started = screen.getByText("started");
      const ended = screen.getByText("ended");
      expect(precedes(started, ended)).toBe(true);
      expect(precedes(ended, dot(container))).toBe(true);
      expect(precedes(dot(container), span(container))).toBe(true);
    });
  });
});
