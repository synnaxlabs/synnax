// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardUnavailable, stubCopyCommand } from "@synnaxlabs/lyra/testutil";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, color, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Log } from "@/log";
import { log as aetherLog } from "@/log/aether";
import { createAetherSetup, DEFAULT_STATE, initialStateOf } from "@/log/testutil";
import { Ranger } from "@/ranger";
import { createSynnaxWrapper } from "@/testutil";

// Partial Aether mock: only intercepts type "log" for controlling worker-computed
// state (empty, scrolling, selectionStart, etc.). All other Aether consumers
// (Status, Flux, etc.) get the real implementation via the test providers.
// Type assertions below follow existing vi.mock patterns (vitest doesn't expose
// module types from importOriginal without import() annotations, which lint forbids).
const mockAetherUse = vi.hoisted(() => vi.fn());
vi.mock("@/aether", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  const realAether = actual.Aether as Record<string, unknown>;
  return {
    ...actual,
    Aether: {
      ...realAether,
      use: (...args: unknown[]) => {
        const opts = args[0] as { type?: string } | undefined;
        if (opts?.type === "log") return mockAetherUse(...args);
        return (realAether.use as (...a: unknown[]) => unknown)(...args);
      },
    },
  };
});

const SynnaxWrapper = createSynnaxWrapper({ client: null });
const Wrapper: FC<PropsWithChildren> = ({ children }) => (
  <SynnaxWrapper>
    <Triggers.Provider>{children}</Triggers.Provider>
  </SynnaxWrapper>
);

const setupAether = createAetherSetup(mockAetherUse);

const renderLog = (props: Partial<Log.BaseProps> = {}) =>
  render(<Log.Base {...props} />, { wrapper: Wrapper });

const getLogDiv = (container: HTMLElement): HTMLElement => {
  const div = container.querySelector(".pluto-log");
  if (div == null) throw new Error(".pluto-log not found");
  return div as HTMLElement;
};

const getAetherInitialState = (): Record<string, unknown> =>
  initialStateOf(mockAetherUse);

// Simulates a worker-pushed state change, which reaches the main thread through
// onAetherChange alone — local setState never fires it.
const pushAetherState = (overrides: Record<string, unknown>): void => {
  const { calls } = mockAetherUse.mock;
  calls[calls.length - 1][0].onAetherChange({ ...DEFAULT_STATE, ...overrides });
};

describe("log/Base", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    setupAether();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  describe("rendering", () => {
    it("should render the empty content when state is empty", () => {
      renderLog();
      expect(screen.getByText("No log entries")).toBeDefined();
    });

    it("should expose the log role", () => {
      renderLog();
      expect(screen.getByRole("log")).toBeDefined();
    });

    it("should show the loading symbol only while loading", () => {
      setupAether({ empty: false, loading: true });
      const { rerender } = renderLog();
      expect(screen.getByLabelText("Loading")).toBeDefined();
      setupAether({ empty: false, loading: false });
      rerender(<Log.Base />);
      expect(screen.queryByLabelText("Loading")).toBeNull();
    });

    it("should show the full loading state while a log has no entries", () => {
      setupAether({ empty: false, loading: true, blank: true });
      const { rerender } = renderLog();
      expect(screen.getByLabelText("Loading entries")).toBeDefined();
      expect(screen.queryByLabelText("Loading")).toBeNull();
      setupAether({ empty: false, loading: true, blank: false });
      rerender(<Log.Base />);
      expect(screen.queryByLabelText("Loading entries")).toBeNull();
      expect(screen.getByLabelText("Loading")).toBeDefined();
    });

    it("should render children when not empty", () => {
      setupAether({ empty: false });
      renderLog({ children: <div data-testid="overlay" /> });
      expect(screen.getByTestId("overlay")).toBeDefined();
    });

    it("should give children the count of new lines", () => {
      setupAether({ empty: false, newLines: 4 });
      const Count = (): ReactElement => <span>{Log.useNewLines()} new</span>;
      renderLog({ children: <Count /> });
      expect(screen.getByText("4 new")).toBeDefined();
    });

    it("should not render children when empty", () => {
      setupAether({ empty: true });
      renderLog({ children: <div data-testid="overlay" /> });
      expect(screen.queryByTestId("overlay")).toBeNull();
    });

    it("should render custom empty content when provided", () => {
      renderLog({ emptyContent: <div data-testid="custom-empty">No data</div> });
      expect(screen.getByTestId("custom-empty")).toBeDefined();
    });

    it("should apply className to the container div", () => {
      const { container } = renderLog({ className: "my-class" });
      const div = container.querySelector(".my-class");
      expect(div).not.toBeNull();
    });
  });

  describe("channel colors", () => {
    it("should send Aether the resolved color of each channel", () => {
      setupAether();
      renderLog({
        channels: [
          log.channelEntryZ.parse({
            channel: 1,
            color: { type: "fixed", value: "#ff0000" },
          }),
          log.channelEntryZ.parse({ channel: 2 }),
        ],
      });
      expect(getAetherInitialState().channelColors).toEqual({
        1: color.construct("#ff0000"),
      });
    });
  });

  describe("onLeave", () => {
    it("should report the last position when the log unmounts", () => {
      setupAether({ position: "42" });
      const onLeave = vi.fn();
      const { unmount } = renderLog({ onLeave });
      expect(onLeave).not.toHaveBeenCalled();
      unmount();
      expect(onLeave).toHaveBeenCalledExactlyOnceWith("42");
    });

    it("should start the log at the position prop", () => {
      setupAether();
      renderLog({ position: "42" });
      expect(mockAetherUse.mock.calls[0][0].initialState.position).toBe("42");
    });
  });

  describe("hold", () => {
    const scrollingResults = (
      setState: ReturnType<typeof vi.fn>,
      state: Record<string, unknown>,
    ): unknown[] =>
      setState.mock.calls
        .map(([updater]) => (typeof updater === "function" ? updater(state) : updater))
        .map((r) => (r as Record<string, unknown>).scrolling);

    it("should sync the hold prop into aether scrolling state", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: false });
      renderLog({ hold: true });
      expect(scrollingResults(setState, state)).toContain(true);
    });

    it("should not pause when the hold prop is false", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: false });
      renderLog({ hold: false });
      expect(scrollingResults(setState, state)).not.toContain(true);
    });

    it("should sync a false hold prop into a paused aether state", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: true });
      renderLog({ hold: false });
      expect(scrollingResults(setState, state)).toContain(false);
    });

    it("should leave aether scrolling alone when no hold prop is given", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: true });
      renderLog();
      const results = scrollingResults(setState, state);
      expect(results).not.toContain(undefined);
      expect(results).not.toContain(false);
    });

    it("should write the pause into aether state on the H trigger", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: false });
      renderLog({ enableTriggers: true });
      fireEvent.keyDown(document.body, { code: "KeyH" });
      fireEvent.keyUp(document.body, { code: "KeyH" });
      expect(scrollingResults(setState, state)).toContain(true);
    });

    it("should write the pause into aether state on scroll up", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: false });
      const { container } = renderLog();
      fireEvent.wheel(getLogDiv(container), { deltaY: -100 });
      expect(scrollingResults(setState, state)).toContain(true);
    });

    it("should call onHold on scroll up", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      const { container } = renderLog({ onHold });
      fireEvent.wheel(getLogDiv(container), { deltaY: -100 });
      expect(onHold).toHaveBeenCalledWith(true);
    });

    it("should not call onHold on scroll down", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      const { container } = renderLog({ onHold });
      fireEvent.wheel(getLogDiv(container), { deltaY: 100 });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should not call onHold on scroll up when already paused", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      const { container } = renderLog({ hold: true, onHold });
      fireEvent.wheel(getLogDiv(container), { deltaY: -100 });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should call onHold with the toggled value on the H trigger", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      renderLog({ onHold, enableTriggers: true });
      fireEvent.keyDown(document.body, { code: "KeyH" });
      fireEvent.keyUp(document.body, { code: "KeyH" });
      expect(onHold).toHaveBeenCalledWith(true);
    });

    it("should call onHold when the worker resumes on its own", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ hold: true, onHold });
      pushAetherState({ scrolling: false, resumedAt: 1 });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should not call onHold when the worker echoes the current hold state", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ hold: true, onHold });
      pushAetherState({ scrolling: true });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should not call onHold when the worker echoes the previous hold state", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ hold: false, onHold });
      pushAetherState({ scrolling: true });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should not call onHold when a stale push still shows the log live", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      renderLog({ hold: true, onHold });
      pushAetherState({ scrolling: false });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should call onHold once per resume", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ hold: true, onHold });
      pushAetherState({ scrolling: false, resumedAt: 1 });
      pushAetherState({ scrolling: false, resumedAt: 1 });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should ignore a resume stamp older than the last one seen", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ hold: true, onHold });
      pushAetherState({ scrolling: false, resumedAt: 2 });
      pushAetherState({ scrolling: false, resumedAt: 1 });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should not call onHold on a worker push when hold is uncontrolled", () => {
      setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      renderLog({ onHold });
      pushAetherState({ scrolling: false, resumedAt: 1 });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should not call onHold on the H trigger when enableTriggers returns false", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      renderLog({ onHold, enableTriggers: () => false });
      fireEvent.keyDown(document.body, { code: "KeyH" });
      fireEvent.keyUp(document.body, { code: "KeyH" });
      expect(onHold).not.toHaveBeenCalled();
    });
  });

  describe("useSeek", () => {
    const TIME = TimeStamp.seconds(42);
    const SeekButton = (): ReactElement => {
      const seek = Log.useSeek();
      return <button onClick={() => seek(TIME)}>Seek</button>;
    };

    it("should pause the log, then seek the worker to the time", () => {
      const { setState, state, seek } = setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      render(
        <Log.Base onHold={onHold}>
          <SeekButton />
        </Log.Base>,
        { wrapper: Wrapper },
      );
      fireEvent.click(screen.getByText("Seek"));
      expect(onHold).toHaveBeenCalledWith(true);
      const last = setState.mock.calls.at(-1)?.[0];
      expect(typeof last === "function" ? last(state).scrolling : undefined).toBe(true);
      expect(seek).toHaveBeenCalledWith(TIME.valueOf().toString());
    });

    it("should only seek a log that is already paused", () => {
      const { seek } = setupAether({ empty: false, scrolling: true });
      const onHold = vi.fn();
      render(
        <Log.Base onHold={onHold}>
          <SeekButton />
        </Log.Base>,
        { wrapper: Wrapper },
      );
      fireEvent.click(screen.getByText("Seek"));
      expect(onHold).not.toHaveBeenCalled();
      expect(seek).toHaveBeenCalledWith(TIME.valueOf().toString());
    });
  });

  describe("range", () => {
    const RANGE = new TimeRange(TimeStamp.seconds(10), TimeStamp.seconds(20));

    const DRAG_HANDLE = "drag-a-range";

    const itemsOf = (range: TimeRange): Haul.Item[] => [
      {
        type: Ranger.HAUL_TYPE,
        key: "range",
        data: { key: "range", name: "Range", timeRange: range.numeric },
      },
    ];

    // A haul source the drop specs drag items out of.
    const DragSource = ({ items }: { items: Haul.Item[] }): ReactElement => {
      const { startDrag, onDragEnd } = Haul.useDrag({ type: "test-source" });
      return (
        <button
          onDragStart={(event) => startDrag({ event, items, preview: null })}
          onDragEnd={onDragEnd}
        >
          {DRAG_HANDLE}
        </button>
      );
    };

    const dropRange = (
      props: Record<string, unknown>,
      items: Haul.Item[] = itemsOf(RANGE),
    ): void => {
      const { container } = render(
        <Haul.Provider>
          <DragSource items={items} />
          <Log.Base {...props} />
        </Haul.Provider>,
        { wrapper: Wrapper },
      );
      fireEvent.dragStart(screen.getByText(DRAG_HANDLE));
      fireEvent.drop(getLogDiv(container));
    };

    it("should pause at the start of a dropped range and report it", () => {
      const { seek } = setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      const onDropRange = vi.fn();
      dropRange({ onHold, onDropRange });
      expect(onHold).toHaveBeenCalledWith(true);
      expect(seek).toHaveBeenCalledWith(RANGE.start.valueOf().toString());
      expect(onDropRange).toHaveBeenCalledWith(RANGE);
    });

    it("should refuse a planned range", () => {
      const { seek } = setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      const onDropRange = vi.fn();
      const planned = new TimeRange(TimeStamp.MAX, TimeStamp.MAX);
      dropRange({ onHold, onDropRange }, itemsOf(planned));
      expect(onHold).not.toHaveBeenCalled();
      expect(seek).not.toHaveBeenCalled();
      expect(onDropRange).not.toHaveBeenCalled();
    });

    it("should refuse a range dragged with no data", () => {
      const { seek } = setupAether({ empty: false, scrolling: false });
      const onDropRange = vi.fn();
      dropRange({ onDropRange }, [{ type: Ranger.HAUL_TYPE, key: "range" }]);
      expect(seek).not.toHaveBeenCalled();
      expect(onDropRange).not.toHaveBeenCalled();
    });

    it("should refuse a dropped range when no handler takes it", () => {
      const { seek } = setupAether({ empty: false, scrolling: false });
      dropRange({});
      expect(seek).not.toHaveBeenCalled();
    });

    it("should send the range to the worker, open-ended ranges included", () => {
      const { setState, state } = setupAether({ empty: false, scrolling: true });
      const open = new TimeRange(TimeStamp.seconds(10), TimeStamp.MAX);
      renderLog({ range: open });
      const ranges = setState.mock.calls.map(
        ([updater]) => (typeof updater === "function" ? updater(state) : updater).range,
      );
      expect(ranges).toContainEqual({
        start: open.start.valueOf().toString(),
        end: TimeStamp.MAX.valueOf().toString(),
      });
    });
  });

  describe("scrollbar", () => {
    // The thumb travels 400 pixels.
    const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 500 });
    const THUMB = { top: 400, height: 100 };

    const dragProgresses = (
      setState: ReturnType<typeof vi.fn>,
      state: Record<string, unknown>,
    ): unknown[] =>
      setState.mock.calls
        .map(([updater]) => (typeof updater === "function" ? updater(state) : updater))
        .map((r) => (r as Record<string, unknown>).dragProgress)
        .slice(-3);

    const press = (container: HTMLElement, clientX: number, clientY: number): void => {
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientX, clientY });
    };

    it("should drag the thumb, then seek to where it lands", () => {
      const { setState, state, seekProgress } = setupAether({
        empty: false,
        scrolling: true,
        region: REGION,
        thumb: THUMB,
      });
      const { container } = renderLog();
      press(container, 396, 450);
      fireEvent.mouseMove(window, { clientX: 396, clientY: 250, buttons: 1 });
      expect(seekProgress).not.toHaveBeenCalled();
      fireEvent.mouseUp(window);
      expect(dragProgresses(setState, state)).toEqual([1, 0.5, -1]);
      expect(seekProgress).toHaveBeenCalledWith(0.5);
    });

    it("should center the thumb where the track is pressed", () => {
      const { seekProgress } = setupAether({
        empty: false,
        scrolling: true,
        region: REGION,
        thumb: THUMB,
      });
      const { container } = renderLog();
      press(container, 396, 100);
      fireEvent.mouseUp(window);
      expect(seekProgress).toHaveBeenCalledWith(0.125);
    });

    it("should select lines when pressed away from the scrollbar", () => {
      const { seekProgress } = setupAether({
        empty: false,
        scrolling: true,
        region: REGION,
        thumb: THUMB,
      });
      const { container } = renderLog();
      press(container, 100, 450);
      fireEvent.mouseUp(window);
      expect(seekProgress).not.toHaveBeenCalled();
    });

    const dragging = () => {
      const aether = setupAether({
        empty: false,
        scrolling: true,
        region: REGION,
        thumb: THUMB,
      });
      const rendered = renderLog();
      press(rendered.container, 396, 450);
      return { ...aether, ...rendered };
    };

    it("should not seek when the thumb is released where it was pressed", () => {
      const { setState, state, seekProgress } = dragging();
      fireEvent.mouseUp(window);
      expect(dragProgresses(setState, state).at(-1)).toBe(-1);
      expect(seekProgress).not.toHaveBeenCalled();
    });

    it("should cancel the drag when the window loses focus", () => {
      const { setState, state, seekProgress } = dragging();
      fireEvent.mouseMove(window, { clientX: 396, clientY: 250, buttons: 1 });
      fireEvent.blur(window);
      expect(dragProgresses(setState, state).at(-1)).toBe(-1);
      fireEvent.mouseUp(window);
      expect(seekProgress).not.toHaveBeenCalled();
    });

    it("should end the drag on a move with no button held", () => {
      const { seekProgress } = dragging();
      fireEvent.mouseMove(window, { clientX: 396, clientY: 250, buttons: 1 });
      fireEvent.mouseMove(window, { clientX: 396, clientY: 50, buttons: 0 });
      expect(seekProgress).toHaveBeenCalledWith(0.5);
      fireEvent.mouseUp(window);
      expect(seekProgress).toHaveBeenCalledTimes(1);
    });

    it("should stop following the pointer after the log unmounts", () => {
      const { setState, seekProgress, unmount } = dragging();
      unmount();
      const calls = setState.mock.calls.length;
      fireEvent.mouseMove(window, { clientX: 396, clientY: 250, buttons: 1 });
      fireEvent.mouseUp(window);
      expect(setState.mock.calls).toHaveLength(calls);
      expect(seekProgress).not.toHaveBeenCalled();
    });
  });

  describe("mouse interactions", () => {
    it("should handle mouse down events on left click", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
        visibleStart: 0,
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.mouseDown(logDiv, { button: 0, clientY: 50 });
      expect(setState).toHaveBeenCalled();
    });

    it("should ignore non-left mouse button on mouse down", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      const callsBefore = setState.mock.calls.length;
      fireEvent.mouseDown(logDiv, { button: 2, clientY: 50 });
      expect(setState.mock.calls.length).toBe(callsBefore);
    });

    it("should handle mouse move events", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.mouseDown(logDiv, { button: 0, clientY: 50 });
      const callsAfterDown = setState.mock.calls.length;
      fireEvent.mouseMove(window, { clientY: 80, buttons: 1 });
      expect(setState.mock.calls.length).toBeGreaterThan(callsAfterDown);
    });

    it("should stop extending the selection on mouse up", () => {
      const { setState } = setupAether({ empty: false, computedLineHeight: 16 });
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 50 });
      fireEvent.mouseUp(window);
      const callsAfterUp = setState.mock.calls.length;
      fireEvent.mouseMove(window, { clientY: 80, buttons: 1 });
      expect(setState.mock.calls.length).toBe(callsAfterUp);
    });

    it("should extend selection with shift+click", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
        visibleStart: 0,
        selectionStart: 0,
        selectionEnd: 0,
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.mouseDown(logDiv, { button: 0, clientY: 100, shiftKey: true });
      expect(setState).toHaveBeenCalled();
    });
  });

  describe("drag past an edge", () => {
    const ROWS = {
      empty: false,
      computedLineHeight: 16,
      rowEntries: [10, 11, 12],
      region: box.construct({ x: 0, y: 0 }, { x: 400, y: 500 }),
    };

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    const applyCalls = (
      setState: ReturnType<typeof vi.fn>,
      from: number,
      state: Record<string, unknown>,
    ): Record<string, unknown> =>
      setState.mock.calls
        .slice(from)
        .reduce(
          (s: Record<string, unknown>, [set]) =>
            typeof set === "function" ? set(s) : set,
          state,
        );

    const advanceFrames = (frames: number) => {
      for (let i = 0; i < frames; i++)
        act(() => {
          vi.advanceTimersToNextFrame();
        });
    };

    // Applies the state updates the log made from the drag on, in order.
    const dragTo = (clientY: number, frames: number, props = {}) => {
      const { setState, state } = setupAether(ROWS);
      const { container } = renderLog(props);
      const before = setState.mock.calls.length;
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      fireEvent.mouseMove(window, { clientY, buttons: 1 });
      advanceFrames(frames);
      return applyCalls(setState, before, state);
    };

    it("should scroll up and select the top row above the log", () => {
      const state = dragTo(-50, 3);
      expect(state.wheelPos).toBeGreaterThan(0);
      expect(state.scrolling).toBe(true);
      expect(state.selectionEnd).toBe(aetherLog.selectRow(0));
    });

    it("should pause the log when it scrolls up", () => {
      const onHold = vi.fn();
      dragTo(-50, 1, { onHold });
      expect(onHold).toHaveBeenCalledWith(true);
    });

    it("should scroll down and select the bottom row below the log", () => {
      const state = dragTo(550, 3);
      expect(state.wheelPos).toBeLessThan(0);
      expect(state.selectionEnd).toBe(aetherLog.selectRow(34));
    });

    it("should scroll faster the farther the pointer is past the edge", () => {
      const near = dragTo(-10, 1).wheelPos;
      const far = dragTo(-100, 1).wheelPos;
      expect(far).toBeGreaterThan(Number(near));
    });

    it("should not scroll while the pointer is inside the log", () => {
      const state = dragTo(100, 3);
      expect(state.wheelPos).toBe(0);
      expect(state.selectionEnd).toBe(aetherLog.selectRow(5));
    });

    it("should mark the log as selecting until mouse up", () => {
      const { setState, state } = setupAether(ROWS);
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      expect(applyCalls(setState, 0, state).selecting).toBe(true);
      fireEvent.mouseUp(window);
      expect(applyCalls(setState, 0, state).selecting).toBe(false);
    });

    it("should stop scrolling on mouse up", () => {
      const { setState } = setupAether(ROWS);
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      fireEvent.mouseMove(window, { clientY: -50, buttons: 1 });
      fireEvent.mouseUp(window);
      const callsAfterUp = setState.mock.calls.length;
      act(() => {
        vi.advanceTimersToNextFrame();
      });
      expect(setState.mock.calls.length).toBe(callsAfterUp);
    });

    it("should stop scrolling when a move arrives with no button held", () => {
      const { setState } = setupAether(ROWS);
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      fireEvent.mouseMove(window, { clientY: -50, buttons: 1 });
      fireEvent.mouseMove(window, { clientY: -60, buttons: 0 });
      const callsAfterRelease = setState.mock.calls.length;
      advanceFrames(1);
      fireEvent.mouseMove(window, { clientY: 80, buttons: 1 });
      expect(setState.mock.calls.length).toBe(callsAfterRelease);
    });

    it("should stop scrolling when the window loses focus", () => {
      const { setState } = setupAether(ROWS);
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      fireEvent.mouseMove(window, { clientY: -50, buttons: 1 });
      fireEvent.blur(window);
      const callsAfterBlur = setState.mock.calls.length;
      advanceFrames(1);
      expect(setState.mock.calls.length).toBe(callsAfterBlur);
    });
  });

  describe("wheel events", () => {
    it("should call setState on scroll up", () => {
      const { setState } = setupAether({ empty: false });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.wheel(logDiv, { deltaY: -100 });
      expect(setState).toHaveBeenCalled();
    });

    it("should call setState on scroll down", () => {
      const { setState } = setupAether({ empty: false, scrolling: false });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.wheel(logDiv, { deltaY: 100 });
      expect(setState).toHaveBeenCalled();
    });
  });

  describe("copy", () => {
    const SELECTED = { empty: false, selectionStart: 0, rowEntries: [0, 1] };

    interface Item {
      data: Record<string, Promise<Blob>>;
    }

    const Messages = (): ReactElement => {
      const { statuses } = Status.useNotifications();
      return (
        <>
          {statuses.map(({ key, variant, message, description }) => (
            <span key={key}>
              <span>{`${variant}: ${message}`}</span>
              {description != null && <span>{description}</span>}
            </span>
          ))}
        </>
      );
    };

    const stubClipboard = () => {
      const write = vi.fn(async (_items: Item[]) => {});
      Object.defineProperty(globalThis, "ClipboardItem", {
        configurable: true,
        value: class implements Item {
          constructor(readonly data: Item["data"]) {}
        },
      });
      Object.defineProperty(navigator, "clipboard", {
        configurable: true,
        value: { write },
      });
      return write;
    };

    it("should leave the copy event alone when nothing is selected", () => {
      const { selection } = setupAether({ empty: false });
      const { container } = renderLog();
      expect(fireEvent.copy(getLogDiv(container))).toBe(true);
      expect(selection).not.toHaveBeenCalled();
    });

    it("should leave the copy event alone when the log has no rows", () => {
      setupAether({ ...SELECTED, selectionEnd: 0, rowEntries: [] });
      const { container } = renderLog();
      expect(fireEvent.copy(getLogDiv(container))).toBe(true);
    });

    it("should start the write within the copy event", async () => {
      const write = stubClipboard();
      setupAether({ ...SELECTED, selectionEnd: 1 });
      const { container } = renderLog();
      await act(async () => {
        expect(fireEvent.copy(getLogDiv(container))).toBe(false);
        expect(write).toHaveBeenCalledTimes(1);
      });
    });

    it("should read the lines from the worker only on a copy", async () => {
      const write = stubClipboard();
      const { selection } = setupAether({ ...SELECTED, selectionEnd: 1 });
      const { container } = renderLog();
      expect(selection).not.toHaveBeenCalled();
      await act(async () => {
        fireEvent.copy(getLogDiv(container));
      });
      expect(selection).toHaveBeenCalledTimes(1);
      const [item] = write.mock.calls[0][0];
      const text = await (await item.data["text/plain"]).text();
      expect(text).toBe("<one>\ntwo");
      const html = await (await item.data["text/html"]).text();
      expect(html).toContain("&lt;one&gt;");
      expect(html).toContain('<span style="color: #ff0000">two</span>');
    });

    it("should copy plain text in a context with no clipboard API", async () => {
      Reflect.deleteProperty(globalThis, "ClipboardItem");
      stubClipboardUnavailable();
      const copied = stubCopyCommand();
      setupAether({ ...SELECTED, selectionEnd: 1 });
      const { container } = renderLog({ children: <Messages /> });
      await act(async () => {
        expect(fireEvent.copy(getLogDiv(container))).toBe(false);
      });
      expect(copied).toHaveBeenCalledWith("<one>\ntwo");
      expect(
        await screen.findByText("success: Copied 2 lines to clipboard"),
      ).toBeDefined();
    });

    it("should report a copy the browser refuses", async () => {
      Reflect.deleteProperty(globalThis, "ClipboardItem");
      stubClipboardUnavailable();
      stubCopyCommand(false);
      setupAether({ ...SELECTED, selectionEnd: 1 });
      const { container } = renderLog({ children: <Messages /> });
      await act(async () => {
        fireEvent.copy(getLogDiv(container));
      });
      expect(
        await screen.findByText("error: Failed to copy to clipboard"),
      ).toBeDefined();
    });

    it("should report the count of copied lines", async () => {
      stubClipboard();
      setupAether({ ...SELECTED, selectionEnd: 1 });
      const { container } = renderLog({ children: <Messages /> });
      await act(async () => {
        fireEvent.copy(getLogDiv(container));
      });
      expect(
        await screen.findByText("success: Copied 2 lines to clipboard"),
      ).toBeDefined();
    });

    it("should warn that a select-all copy leaves out stored values", async () => {
      stubClipboard();
      setupAether({ ...SELECTED, selectionEnd: Number.MAX_SAFE_INTEGER }, true);
      const { container } = renderLog({ children: <Messages /> });
      await act(async () => {
        fireEvent.copy(getLogDiv(container));
      });
      expect(
        await screen.findByText("warning: Copied 2 lines to clipboard"),
      ).toBeDefined();
      expect(screen.getByText(/not every stored value/)).toBeDefined();
    });
  });

  describe("channel name resolution", () => {
    it("should pass channels to aether state", () => {
      const channels = [1, 2].map((channel) => log.channelEntryZ.parse({ channel }));
      renderLog({ channels });
      expect(mockAetherUse).toHaveBeenCalled();
      expect(getAetherInitialState().channels).toEqual(channels);
    });
  });

  describe("props forwarding", () => {
    it("should pass channelNamesHidden to aether state", () => {
      renderLog({ channelNamesHidden: true });
      expect(getAetherInitialState().channelNamesHidden).toBe(true);
    });

    it("should pass timestampPrecision to aether state", () => {
      renderLog({ timestampPrecision: 3 });
      expect(getAetherInitialState().timestampPrecision).toBe(3);
    });

    it("should default visible to true", () => {
      renderLog();
      expect(getAetherInitialState().visible).toBe(true);
    });

    it("should pass channels with configs to aether state", () => {
      const channels = [
        log.channelEntryZ.parse({
          channel: 1,
          color: { type: "fixed", value: "#ff0000" },
        }),
        log.channelEntryZ.parse({ channel: 2 }),
      ];
      renderLog({ channels });
      expect(getAetherInitialState().channels).toEqual(channels);
    });
  });

  describe("keyboard triggers", () => {
    const PRIMED_STATE = {
      ...DEFAULT_STATE,
      empty: false,
      selectionStart: 2,
      selectionEnd: 7,
    };

    const findUpdaterResult = (
      setState: ReturnType<typeof vi.fn>,
      predicate: (result: Record<string, unknown>) => boolean,
    ): Record<string, unknown> | undefined => {
      for (const call of setState.mock.calls) {
        const updater = call[0];
        if (typeof updater !== "function") continue;
        const result = updater(PRIMED_STATE);
        if (predicate(result)) return result;
      }
      return undefined;
    };

    const fireCtrlA = () => {
      fireEvent.keyDown(document.body, { code: "ControlLeft" });
      fireEvent.keyDown(document.body, { code: "KeyA", ctrlKey: true });
      fireEvent.keyUp(document.body, { code: "KeyA", ctrlKey: true });
      fireEvent.keyUp(document.body, { code: "ControlLeft" });
    };

    const isSelectAll = (r: Record<string, unknown>) =>
      r.selectionStart === 0 && r.selectionEnd === Number.MAX_SAFE_INTEGER;
    const isClearSelection = (r: Record<string, unknown>) =>
      r.selectionStart === -1 && r.selectionEnd === -1;

    it("should fire setState selecting all entries on Ctrl+A when enableTriggers is true", () => {
      const { setState } = setupAether({ empty: false });
      renderLog({ enableTriggers: true });
      fireCtrlA();
      expect(findUpdaterResult(setState, isSelectAll)).toBeDefined();
    });

    it("should not fire setState on Ctrl+A when enableTriggers returns false", () => {
      const { setState } = setupAether({ empty: false });
      renderLog({ enableTriggers: () => false });
      fireCtrlA();
      expect(findUpdaterResult(setState, isSelectAll)).toBeUndefined();
    });

    it("should fire setState selecting all on Ctrl+A when enableTriggers is undefined", () => {
      const { setState } = setupAether({ empty: false });
      renderLog();
      fireCtrlA();
      expect(findUpdaterResult(setState, isSelectAll)).toBeDefined();
    });

    it("should clear selection on Escape when enableTriggers is true", () => {
      const { setState } = setupAether({ empty: false });
      renderLog({ enableTriggers: true });
      fireEvent.keyDown(document.body, { code: "Escape" });
      fireEvent.keyUp(document.body, { code: "Escape" });
      expect(findUpdaterResult(setState, isClearSelection)).toBeDefined();
    });

    it("should not clear selection on Escape when enableTriggers returns false", () => {
      const { setState } = setupAether({ empty: false });
      renderLog({ enableTriggers: () => false });
      fireEvent.keyDown(document.body, { code: "Escape" });
      fireEvent.keyUp(document.body, { code: "Escape" });
      expect(findUpdaterResult(setState, isClearSelection)).toBeUndefined();
    });
  });

  describe("mouseYToEntryIndex", () => {
    it("should handle mouse down when computedLineHeight is 0", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 0,
        visibleStart: 0,
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.mouseDown(logDiv, { button: 0, clientY: 100 });
      expect(setState).toHaveBeenCalled();
    });

    it("should select the entry of a wrapped row", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
        rowEntries: [4, 4, 4, 5],
        region: box.construct({ x: 0, y: 0 }, { width: 400, height: 600 }),
      });
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      const update = setState.mock.calls[setState.mock.calls.length - 1][0];
      expect(update({ selectionStart: -1, selectionEnd: -1 })).toMatchObject({
        selectionStart: 4,
      });
    });

    it("should select the last shown entry below the last row", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
        rowEntries: [0, 0, 1],
        region: box.construct({ x: 0, y: 0 }, { width: 400, height: 600 }),
      });
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 400 });
      const update = setState.mock.calls[setState.mock.calls.length - 1][0];
      expect(update({ selectionStart: -1, selectionEnd: -1 })).toMatchObject({
        selectionStart: 1,
      });
    });

    it("should compute entry index from clientY position", () => {
      const { setState } = setupAether({
        empty: false,
        computedLineHeight: 16,
        visibleStart: 5,
        region: { one: { x: 0, y: 100 }, two: { x: 400, y: 600 } },
      });
      const { container } = renderLog();
      const logDiv = getLogDiv(container);
      fireEvent.mouseDown(logDiv, { button: 0, clientY: 150 });
      expect(setState).toHaveBeenCalled();
    });
  });
});
