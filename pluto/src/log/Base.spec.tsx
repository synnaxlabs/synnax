// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardUnavailable, stubCopyCommand } from "@synnaxlabs/lyra/testutil";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, color, runtime } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Log } from "@/log";
import { log as aetherLog } from "@/log/aether";
import { createAetherSetup, DEFAULT_STATE, initialStateOf } from "@/log/testutil";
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

  describe("links", () => {
    const LINK_KEY = runtime.getOS() === "macOS" ? "metaKey" : "ctrlKey";
    const OTHER_KEY = LINK_KEY === "metaKey" ? "ctrlKey" : "metaKey";
    const HOVERED = "pluto-log--link-hovered";
    const REGION = box.construct({ x: 100, y: 50 }, { width: 400, height: 500 });
    // The links pass the schema of the worker, so they hold what the worker sends.
    const [RUN, FILE] = aetherLog.logStateZ.shape.links.parse([
      {
        kind: "url",
        target: "https://example.com/run/1",
        color: "#ff0000",
        regions: [box.construct(140, 80, 200, 16)],
      },
      {
        kind: "path",
        target: "/var/log/run.log",
        color: "#00ff00",
        regions: [box.construct(140, 96, 128, 16)],
      },
    ]);
    const ON_RUN = { clientX: 150, clientY: 88 };
    const ON_FILE = { clientX: 150, clientY: 104 };
    const OFF = { clientX: 120, clientY: 300 };

    const setupLinks = (links: unknown[] = [RUN, FILE]) =>
      setupAether({ empty: false, region: REGION, links });

    // The tooltip of a link uses the popover API, which jsdom does not have.
    beforeEach(() => {
      HTMLElement.prototype.showPopover = () => {};
      HTMLElement.prototype.hidePopover = () => {};
    });

    // jsdom never opens a popover, so the tooltip stays hidden to a role query.
    const tooltip = (): HTMLElement | null =>
      screen.queryByRole("tooltip", { hidden: true });

    // Returns the place of each underline, from the top left of the log.
    const underlines = (container: HTMLElement): Record<string, string>[] =>
      Array.from(container.querySelectorAll<HTMLElement>(".pluto-log__link")).map(
        ({ style: { left, top, width, height, color } }) => ({
          left,
          top,
          width,
          height,
          color,
        }),
      );

    const cssColor = (value: string): string => {
      const probe = document.createElement("span");
      probe.style.color = value;
      return probe.style.color;
    };

    it("should not find a link below a child of the log", () => {
      setupLinks();
      const onLinkOpen = vi.fn();
      const { container } = renderLog({ onLinkOpen, children: <button>Pause</button> });
      const child = screen.getByRole("button", { name: "Pause" });
      fireEvent.mouseMove(child, ON_RUN);
      expect(underlines(container)).toEqual([]);
      fireEvent.mouseDown(child, { button: 0, ...ON_RUN, [LINK_KEY]: true });
      expect(onLinkOpen).not.toHaveBeenCalled();
    });

    describe("hover", () => {
      it("should underline the link below the pointer", () => {
        setupLinks();
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        expect(underlines(container)).toEqual([
          {
            left: "40px",
            top: "30px",
            width: "200px",
            height: "16px",
            color: cssColor(RUN.color),
          },
        ]);
        expect(cssColor(RUN.color)).not.toBe("");
      });

      it("should underline each row of a wrapped link", () => {
        const regions = [
          box.construct(400, 80, 100, 16),
          box.construct(106, 96, 60, 16),
        ];
        setupLinks([{ ...RUN, regions }]);
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), { clientX: 110, clientY: 104 });
        expect(underlines(container)).toMatchObject([
          { left: "300px", top: "30px", width: "100px" },
          { left: "6px", top: "46px", width: "60px" },
        ]);
      });

      it("should show the target of the link in a tooltip", () => {
        setupLinks();
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_FILE);
        expect(tooltip()?.textContent).toBe(FILE.target);
      });

      it("should show the pointer cursor only over a link", () => {
        setupLinks();
        const { container } = renderLog();
        const div = getLogDiv(container);
        expect(div.classList.contains(HOVERED)).toBe(false);
        fireEvent.mouseMove(div, ON_RUN);
        expect(div.classList.contains(HOVERED)).toBe(true);
        fireEvent.mouseMove(div, OFF);
        expect(div.classList.contains(HOVERED)).toBe(false);
      });

      it("should follow the pointer from one link to the next", () => {
        setupLinks();
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        fireEvent.mouseMove(getLogDiv(container), ON_FILE);
        expect(underlines(container)).toMatchObject([{ top: "46px", width: "128px" }]);
        expect(tooltip()?.textContent).toBe(FILE.target);
      });

      it("should hide the underline and the tooltip off the link", () => {
        setupLinks();
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        expect(tooltip()).not.toBeNull();
        fireEvent.mouseMove(getLogDiv(container), OFF);
        expect(underlines(container)).toEqual([]);
        expect(tooltip()).toBeNull();
      });

      it("should hide the underline when the pointer leaves the log", () => {
        setupLinks();
        const { container } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        expect(underlines(container)).toHaveLength(1);
        fireEvent.mouseLeave(getLogDiv(container));
        expect(underlines(container)).toEqual([]);
        expect(tooltip()).toBeNull();
      });

      it("should keep the hover on a link that did not move", () => {
        setupLinks();
        const { container, rerender } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        const shown = tooltip();
        expect(shown).not.toBeNull();
        // Each state from the worker arrives as a copy.
        setupLinks(structuredClone([RUN, FILE]));
        rerender(<Log.Base />);
        expect(underlines(container)).toHaveLength(1);
        expect(getLogDiv(container).classList.contains(HOVERED)).toBe(true);
        expect(tooltip()).toBe(shown);
      });

      it("should hide the underline of a link that moved", () => {
        setupLinks();
        const { container, rerender } = renderLog();
        fireEvent.mouseMove(getLogDiv(container), ON_RUN);
        setupLinks([{ ...RUN, regions: [box.construct(140, 64, 200, 16)] }, FILE]);
        rerender(<Log.Base />);
        expect(underlines(container)).toEqual([]);
        expect(getLogDiv(container).classList.contains(HOVERED)).toBe(false);
      });

      it("should not write to the worker state", () => {
        const { setState } = setupLinks();
        const { container } = renderLog();
        const div = getLogDiv(container);
        const writes = setState.mock.calls.length;
        fireEvent.mouseMove(div, ON_RUN);
        expect(underlines(container)).toHaveLength(1);
        fireEvent.mouseMove(div, ON_FILE);
        fireEvent.mouseMove(div, OFF);
        fireEvent.mouseLeave(div);
        expect(setState.mock.calls.length).toBe(writes);
      });
    });

    describe("click", () => {
      it("should open the link on a click with the link key", () => {
        setupLinks();
        const onLinkOpen = vi.fn();
        const { container } = renderLog({ onLinkOpen });
        fireEvent.mouseDown(getLogDiv(container), {
          button: 0,
          ...ON_FILE,
          [LINK_KEY]: true,
        });
        expect(onLinkOpen).toHaveBeenCalledExactlyOnceWith({
          kind: "path",
          target: FILE.target,
        });
      });

      it("should not select the line on a click that opens a link", () => {
        const { setState } = setupLinks();
        const { container } = renderLog({ onLinkOpen: vi.fn() });
        const writes = setState.mock.calls.length;
        fireEvent.mouseDown(getLogDiv(container), {
          button: 0,
          ...ON_RUN,
          [LINK_KEY]: true,
        });
        expect(setState.mock.calls.length).toBe(writes);
      });

      it.each([
        ["with no key on a link", ON_RUN, {}],
        ["with the link key off a link", OFF, { [LINK_KEY]: true }],
        ["with the other modifier key on a link", ON_RUN, { [OTHER_KEY]: true }],
      ])("should select the line on a click %s", (_, point, keys) => {
        const { setState } = setupLinks();
        const onLinkOpen = vi.fn();
        const { container } = renderLog({ onLinkOpen });
        const writes = setState.mock.calls.length;
        fireEvent.mouseDown(getLogDiv(container), { button: 0, ...point, ...keys });
        expect(onLinkOpen).not.toHaveBeenCalled();
        expect(setState.mock.calls.length).toBeGreaterThan(writes);
      });

      it("should report a link that fails to open", async () => {
        setupLinks();
        const onLinkOpen = vi.fn().mockRejectedValue(new Error("no such file"));
        const { container } = renderLog({ onLinkOpen, children: <Messages /> });
        await act(async () => {
          fireEvent.mouseDown(getLogDiv(container), {
            button: 0,
            ...ON_FILE,
            [LINK_KEY]: true,
          });
        });
        expect(await screen.findByText("error: Failed to open link")).toBeDefined();
        expect(screen.getByText("no such file")).toBeDefined();
      });

      it("should ignore a click on a link when the host opens no links", async () => {
        const { setState } = setupLinks();
        const { container } = renderLog({ children: <Messages /> });
        const writes = setState.mock.calls.length;
        await act(async () => {
          fireEvent.mouseDown(getLogDiv(container), {
            button: 0,
            ...ON_RUN,
            [LINK_KEY]: true,
          });
          expect(setState.mock.calls.length).toBe(writes);
        });
        expect(screen.queryByText("error: Failed to open link")).toBeNull();
      });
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
