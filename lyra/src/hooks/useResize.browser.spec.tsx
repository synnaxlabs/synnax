// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeSpan } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { type ReactElement, useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { describe, expect, it, type Mock, vi } from "vitest";
import { page, server } from "vitest/browser";

import { useResize, type UseResizeHandler } from "@/hooks";
import { renderThemed, withScrollbars } from "@/styletest";
import { clickInPage } from "@/testutil";

const BOX = { width: 100, height: 50 };

const DEBOUNCE = TimeSpan.seconds(1);

/** Swaps its box for a new one of the same size and place. */
const Swap = ({ onResize }: { onResize: UseResizeHandler }): ReactElement => {
  const [first, setFirst] = useState(true);
  const ref = useResize(onResize);
  return (
    <>
      <button onClick={() => setFirst((prev) => !prev)}>Swap</button>
      {first ? (
        <div key="first" data-testid="box" ref={ref} style={BOX} />
      ) : (
        <div key="second" data-testid="box" ref={ref} style={BOX} />
      )}
    </>
  );
};

/** Moves a debounced ref from one box to another box of the same size. */
const Move = ({ onResize }: { onResize: UseResizeHandler }): ReactElement => {
  const [first, setFirst] = useState(true);
  const ref = useResize(onResize, { debounce: DEBOUNCE });
  return (
    <>
      <button onClick={() => setFirst(false)}>Move</button>
      <div data-testid="first" ref={first ? ref : undefined} style={BOX} />
      <div data-testid="second" ref={first ? undefined : ref} style={BOX} />
    </>
  );
};

/**
 * Renders again inside the callback of a deeper observer, with a new handler for the
 * element of useResize above it.
 */
const Nested = ({
  onResize,
}: {
  onResize: (renders: number) => void;
}): ReactElement => {
  const [width, setWidth] = useState(10);
  const [renders, setRenders] = useState(0);
  const ref = useResize(() => onResize(renders));
  const deepRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const deep = deepRef.current;
    if (deep == null) return;
    const observer = new ResizeObserver(() =>
      flushSync(() => setRenders((r) => r + 1)),
    );
    observer.observe(deep);
    return () => observer.disconnect();
  }, []);
  return (
    <div>
      <button onClick={() => setWidth((w) => w + 10)}>Grow</button>
      <div data-testid="box" ref={ref} style={BOX} />
      <div>
        <div>
          <div data-testid="deep" ref={deepRef} style={{ width, height: 10 }} />
        </div>
      </div>
    </div>
  );
};

/**
 * Grows its box on demand and toggles whether useResize observes it. The box keeps the
 * ref callback of its first render, so only the effect of useResize can observe again.
 */
const Toggle = ({
  onResize,
  enabled: initial,
}: {
  onResize: UseResizeHandler;
  enabled: boolean;
}): ReactElement => {
  const [enabled, setEnabled] = useState(initial);
  const [width, setWidth] = useState(BOX.width);
  const ref = useResize(onResize, { enabled });
  const [stableRef] = useState(() => ref);
  return (
    <>
      <button onClick={() => setEnabled((prev) => !prev)}>Toggle</button>
      <button onClick={() => setWidth((w) => w + 10)}>Grow</button>
      <div data-testid="box" ref={stableRef} style={{ ...BOX, width }} />
    </>
  );
};

/** Scrolls its content once a press on Fill makes it taller than the box. */
const Scroller = ({ onResize }: { onResize: UseResizeHandler }): ReactElement => {
  const [height, setHeight] = useState(10);
  const ref = useResize(onResize, { inner: true });
  return (
    <>
      <button onClick={() => setHeight(500)}>Fill</button>
      <div
        data-testid="box"
        ref={ref}
        style={{ width: 100.5, height: 50, border: "3px solid", overflow: "auto" }}
      >
        <div style={{ height }} />
      </div>
    </>
  );
};

const byTestId = (id: string): HTMLElement => {
  const el = page.getByTestId(id).element();
  if (!(el instanceof HTMLElement)) throw new Error(`${id} is not an HTML element`);
  return el;
};

/**
 * Resolves after the next rendering update delivers resize observations to the
 * observers of el. In a frame outside the viewport, WebKit runs at most one animation
 * frame per 10 s, but it still delivers observations.
 */
const observed = (el: Element): Promise<void> =>
  new Promise((resolve) => {
    // An observer made after the observers of el gets its report after theirs.
    const probe = new ResizeObserver(() => {
      probe.disconnect();
      // Go on after the update, once a loop error has fired, so that an observer the
      // spec makes does not join the update. A message is not a timer, so fake timers
      // and timer throttling do not hold it.
      const { port1, port2 } = new MessageChannel();
      port1.onmessage = () => {
        port1.close();
        resolve();
      };
      port2.postMessage(null);
    });
    probe.observe(el);
  });

const expectReports = async (onResize: Mock, count: number): Promise<void> => {
  await observed(byTestId("box"));
  expect(onResize).toHaveBeenCalledTimes(count);
};

describe("useResize", () => {
  it("should report the first box of an element that replaces another", async () => {
    const onResize = vi.fn();
    await renderThemed(<Swap onResize={onResize} />);
    await expectReports(onResize, 1);
    await clickInPage(page.getByRole("button", { name: "Swap" }));
    await expectReports(onResize, 2);
  });

  it("should report the box inside the borders, and again when a bar shows", async () => {
    await withScrollbars(async () => {
      const onResize = vi.fn();
      await renderThemed(<Scroller onResize={onResize} />);
      const el = byTestId("box");
      const inner = (): box.Box => {
        const { left, top, width, height } = el.getBoundingClientRect();
        const { offsetWidth, offsetHeight, clientWidth, clientHeight } = el;
        return box.construct(
          { x: left + 3, y: top + 3 },
          {
            width: width - (offsetWidth - clientWidth),
            height: height - (offsetHeight - clientHeight),
          },
        );
      };
      await expectReports(onResize, 1);
      expect(onResize.mock.lastCall?.[0]).toEqual(inner());
      const { width } = box.dims(inner());
      await clickInPage(page.getByRole("button", { name: "Fill" }));
      // Only WebKit shows a scroll bar here.
      const hasBar = server.browser === "webkit";
      if (hasBar) expect(el.clientWidth).toBeLessThan(width);
      await expectReports(onResize, hasBar ? 2 : 1);
      expect(onResize.mock.lastCall?.[0]).toEqual(inner());
    });
  });

  it("should drop a pending report when the element changes", async () => {
    vi.useFakeTimers();
    try {
      const onResize = vi.fn();
      await renderThemed(<Move onResize={onResize} />);
      await observed(byTestId("first"));
      await clickInPage(page.getByRole("button", { name: "Move" }));
      const second = byTestId("second");
      await observed(second);
      vi.advanceTimersByTime(DEBOUNCE.milliseconds);
      expect(onResize).toHaveBeenCalledTimes(1);
      expect(mustAt(onResize.mock.calls, 0)[1]).toBe(second);
    } finally {
      vi.useRealTimers();
    }
  });

  it("should not observe again when a deeper callback renders", async () => {
    const errors: string[] = [];
    const onError = (e: ErrorEvent): void => {
      errors.push(e.message);
    };
    window.addEventListener("error", onError);
    try {
      const onResize = vi.fn();
      await renderThemed(<Nested onResize={onResize} />);
      await expectReports(onResize, 1);
      await clickInPage(page.getByRole("button", { name: "Grow" }));
      await observed(byTestId("deep"));
      expect(errors).toEqual([]);
    } finally {
      window.removeEventListener("error", onError);
    }
  });

  it("should not call the handler when it is disabled", async () => {
    const onResize = vi.fn();
    await renderThemed(<Toggle onResize={onResize} enabled={false} />);
    await clickInPage(page.getByRole("button", { name: "Grow" }));
    await expectReports(onResize, 0);
  });

  it("should stop calling the handler after it is disabled", async () => {
    const onResize = vi.fn();
    await renderThemed(<Toggle onResize={onResize} enabled />);
    await expectReports(onResize, 1);
    await clickInPage(page.getByRole("button", { name: "Toggle" }));
    await clickInPage(page.getByRole("button", { name: "Grow" }));
    await expectReports(onResize, 1);
  });

  it("should call the handler after it is enabled", async () => {
    const onResize = vi.fn();
    await renderThemed(<Toggle onResize={onResize} enabled={false} />);
    await clickInPage(page.getByRole("button", { name: "Toggle" }));
    await expectReports(onResize, 1);
    await clickInPage(page.getByRole("button", { name: "Grow" }));
    await expectReports(onResize, 2);
  });

  it("should report a box that grew while it was disabled", async () => {
    const onResize = vi.fn();
    await renderThemed(<Toggle onResize={onResize} enabled />);
    await expectReports(onResize, 1);
    await clickInPage(page.getByRole("button", { name: "Toggle" }));
    await clickInPage(page.getByRole("button", { name: "Grow" }));
    await clickInPage(page.getByRole("button", { name: "Toggle" }));
    await expectReports(onResize, 2);
    expect(box.width(mustAt(onResize.mock.calls, 1)[0])).toBe(BOX.width + 10);
  });
});
