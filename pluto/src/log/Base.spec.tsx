// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log } from "@synnaxlabs/client";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { stubClipboardUnavailable, stubCopyCommand } from "@synnaxlabs/lyra/testutil";
import { box, color, TimeStamp } from "@synnaxlabs/x";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, type Mock, vi } from "vitest";

import { Log } from "@/log";
import { createAetherSetup, DEFAULT_STATE, initialStateOf } from "@/log/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { canvasTest } from "@/vis/render/testutil";

// Controls the worker-computed log state, such as empty, scrolling, and selectionStart.
const mockAetherUse = vi.hoisted(() => vi.fn());
vi.mock("@/aether", async (importOriginal) => {
  const { mockLogAether } = await import("@/log/testutil");
  return await mockLogAether(importOriginal, mockAetherUse);
});

// The keys of the log commands, as the Console binds them.
const BINDINGS: Record<string, string[]> = {
  [Log.SELECT_ALL_COMMAND]: ["Mod+A"],
  [Log.CLEAR_SELECTION_COMMAND]: ["Escape"],
  [Log.HOLD_COMMAND]: ["H"],
};

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  renderContext: canvasTest.record(),
});
const Wrapper: FC<PropsWithChildren> = ({ children }) => (
  <SynnaxWrapper>
    <Shortcut.Provider bindings={BINDINGS} os="Linux">
      {children}
    </Shortcut.Provider>
  </SynnaxWrapper>
);

const press = (init: KeyboardEventInit): void => {
  fireEvent.keyDown(document.body, init);
  fireEvent.keyUp(document.body, init);
};

const pressH = (): void => press({ code: "KeyH", key: "h" });
const pressEscape = (): void => press({ code: "Escape", key: "Escape" });
const pressCtrlA = (): void => press({ code: "KeyA", key: "a", ctrlKey: true });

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

    it("should give its children how far back a filtered log has searched", () => {
      const SearchedTo = (): ReactElement => <span>to {Log.useSearchedTo()}.</span>;
      setupAether({ empty: false, searchedTo: "86400000000000" });
      const { rerender } = renderLog({ timeZone: "UTC", children: <SearchedTo /> });
      const time = new TimeStamp(86400000000000n).toString("dateTime", "UTC");
      expect(screen.getByText(/^to /).textContent).toBe(`to ${time}.`);
      setupAether({ empty: false, searchedTo: "" });
      rerender(
        <Log.Base timeZone="UTC">
          <SearchedTo />
        </Log.Base>,
      );
      expect(screen.getByText(/^to /).textContent).toBe("to .");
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

    it("should tell children that lines arrived unseen", () => {
      setupAether({ empty: false, unseen: true });
      const Dot = (): ReactElement => (
        <span>{Log.useUnseen() ? "unseen" : "seen"}</span>
      );
      renderLog({ children: <Dot /> });
      expect(screen.getByText("unseen")).toBeDefined();
    });

    // A filter that matches nothing empties the log, and its controls must stay.
    it("should render children beside the empty content", () => {
      setupAether({ empty: true });
      renderLog({ children: <div data-testid="overlay" /> });
      expect(screen.getByTestId("overlay")).toBeDefined();
      expect(screen.getByText("No log entries")).toBeDefined();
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
    // Makes the next hold wait for the spec to settle its reply.
    const deferHold = (hold: Mock<(paused: boolean) => Promise<boolean>>) => {
      const reply: { settle: (ok: boolean) => void } = { settle: () => {} };
      hold.mockImplementationOnce(
        async (paused: boolean) =>
          await new Promise<boolean>((resolve, reject) => {
            reply.settle = (ok) =>
              ok ? resolve(paused) : reject(new Error("timeout"));
          }),
      );
      return async (ok = true) => await act(async () => reply.settle(ok));
    };

    const renderHeld = (hold: boolean | undefined, onHold = vi.fn()) => {
      const { rerender, unmount } = renderLog({ hold, onHold });
      return {
        onHold,
        unmount,
        holdTo: (next: boolean) => rerender(<Log.Base hold={next} onHold={onHold} />),
      };
    };

    it("should start the worker paused for a hold prop", () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      renderLog({ hold: true });
      expect(getAetherInitialState().scrolling).toBe(true);
      expect(hold).not.toHaveBeenCalled();
    });

    it("should start the worker live for a false hold prop", () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      renderLog({ hold: false });
      expect(getAetherInitialState().scrolling).toBe(false);
      expect(hold).not.toHaveBeenCalled();
    });

    it("should send a hold prop that changes to the worker", () => {
      const { hold } = setupAether({ empty: false, scrolling: true });
      renderHeld(true).holdTo(false);
      expect(hold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should send no hold when no hold prop is given", () => {
      const { hold } = setupAether({ empty: false, scrolling: true });
      renderLog();
      expect(hold).not.toHaveBeenCalled();
    });

    it("should toggle the hold on H", () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      renderLog();
      pressH();
      expect(hold).toHaveBeenCalledWith(true);
    });

    it("should call onHold when the worker pauses", () => {
      setupAether({ empty: false, scrolling: false });
      const { onHold } = renderHeld(false);
      pushAetherState({ scrolling: true });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(true);
    });

    it("should not call onHold for a wheel alone", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      const { container } = renderLog({ onHold });
      fireEvent.wheel(getLogDiv(container), { deltaY: -100 });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should call onHold when the worker applies H", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      renderLog({ onHold });
      pressH();
      pushAetherState({ scrolling: true });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(true);
    });

    it("should call onHold when the worker resumes on its own", () => {
      setupAether({ empty: false, scrolling: true });
      const { onHold } = renderHeld(true);
      pushAetherState({ scrolling: false });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should not call onHold when the worker echoes the current hold state", () => {
      setupAether({ empty: false, scrolling: true });
      const { onHold } = renderHeld(true);
      pushAetherState({ scrolling: true });
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should not call onHold when the worker applies a hold the caller set", async () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      const reply = deferHold(hold);
      const { onHold, holdTo } = renderHeld(false);
      holdTo(true);
      pushAetherState({ scrolling: true });
      await reply();
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should ignore a push sent before the worker applies a pause", async () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      const reply = deferHold(hold);
      const { onHold, holdTo } = renderHeld(false);
      holdTo(true);
      // The push still shows the log live.
      pushAetherState({ scrolling: false });
      pushAetherState({ scrolling: true });
      await reply();
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should ignore a push sent before the worker applies a resume", async () => {
      const { hold } = setupAether({ empty: false, scrolling: true });
      const reply = deferHold(hold);
      const { onHold, holdTo } = renderHeld(true);
      holdTo(false);
      pushAetherState({ scrolling: true });
      pushAetherState({ scrolling: false });
      await reply();
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should call onHold once per resume", () => {
      setupAether({ empty: false, scrolling: true });
      const { onHold } = renderHeld(true);
      pushAetherState({ scrolling: false });
      pushAetherState({ scrolling: false });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should report a pause the worker makes right after it applies a hold", async () => {
      const { hold } = setupAether({ empty: false, scrolling: true });
      const reply = deferHold(hold);
      const { onHold, holdTo } = renderHeld(true);
      holdTo(false);
      pushAetherState({ scrolling: false });
      pushAetherState({ scrolling: true });
      await reply();
      expect(onHold).toHaveBeenCalledExactlyOnceWith(true);
    });

    it("should stop waiting for a hold whose reply fails", async () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      const reply = deferHold(hold);
      const { onHold, holdTo } = renderHeld(false);
      holdTo(true);
      pushAetherState({ scrolling: true });
      await reply(false);
      pushAetherState({ scrolling: false });
      expect(onHold).toHaveBeenCalledExactlyOnceWith(false);
    });

    it("should not call onHold for a hold whose reply comes after an unmount", async () => {
      const { hold } = setupAether({ empty: false, scrolling: false });
      const reply = deferHold(hold);
      const { onHold, holdTo, unmount } = renderHeld(false);
      holdTo(true);
      pushAetherState({ scrolling: false });
      unmount();
      await reply(false);
      expect(onHold).not.toHaveBeenCalled();
    });

    it("should call onHold for a log whose hold is not controlled", () => {
      setupAether({ empty: false, scrolling: false });
      const onHold = vi.fn();
      renderLog({ onHold });
      pushAetherState({ scrolling: true });
      pushAetherState({ scrolling: false });
      expect(onHold.mock.calls).toEqual([[true], [false]]);
    });
  });

  describe("mouse interactions", () => {
    const pressAt = (container: HTMLElement, init: MouseEventInit = {}) =>
      fireEvent.mouseDown(getLogDiv(container), { button: 0, ...init });
    const moveTo = (clientY: number, buttons = 1) =>
      fireEvent.mouseMove(window, { buttons, clientX: 10, clientY });

    it("should send a press at the pointer for a left click", () => {
      const { press } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container, { clientX: 30, clientY: 50 });
      expect(press).toHaveBeenCalledExactlyOnceWith({ x: 30, y: 50 }, false);
    });

    it("should ignore a button other than the left", () => {
      const { press } = setupAether({ empty: false });
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 2 });
      expect(press).not.toHaveBeenCalled();
    });

    it("should send each move of a drag to the worker", () => {
      const { drag } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container);
      moveTo(90);
      moveTo(120);
      expect(drag.mock.calls).toEqual([[{ x: 10, y: 90 }], [{ x: 10, y: 120 }]]);
    });

    it("should send a press, its moves, and its release in order", () => {
      const { press, drag, release } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container);
      moveTo(90);
      fireEvent.mouseUp(window);
      const [pressed] = press.mock.invocationCallOrder;
      const [moved] = drag.mock.invocationCallOrder;
      const [released] = release.mock.invocationCallOrder;
      expect(pressed).toBeLessThan(moved);
      expect(moved).toBeLessThan(released);
    });

    it("should stop sending moves when the button comes up", () => {
      const { drag, release } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container);
      fireEvent.mouseUp(window);
      moveTo(80);
      expect(drag).not.toHaveBeenCalled();
      expect(release).toHaveBeenCalledOnce();
    });

    it("should keep one drag for a press that comes before the last release", () => {
      const { drag } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container);
      pressAt(container);
      moveTo(80);
      expect(drag).toHaveBeenCalledOnce();
    });

    it("should drag the end of a shift-click selection", () => {
      const { press, drag, release } = setupAether({ empty: false });
      const { container } = renderLog();
      pressAt(container, { shiftKey: true, clientX: 30, clientY: 50 });
      moveTo(90);
      fireEvent.mouseUp(window);
      expect(press).toHaveBeenCalledExactlyOnceWith({ x: 30, y: 50 }, true);
      expect(drag).toHaveBeenCalledExactlyOnceWith({ x: 10, y: 90 });
      expect(release).toHaveBeenCalledOnce();
    });

    it("should end the drag when the log unmounts", () => {
      const { drag, release } = setupAether({ empty: false });
      const { container, unmount } = renderLog();
      pressAt(container);
      unmount();
      moveTo(80);
      expect(drag).not.toHaveBeenCalled();
      expect(release).not.toHaveBeenCalled();
    });
  });

  describe("drag past an edge", () => {
    const REGION = {
      empty: false,
      region: box.construct({ x: 0, y: 0 }, { x: 400, y: 500 }),
    };

    beforeEach(() => {
      vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    });

    afterEach(() => {
      vi.useRealTimers();
    });

    const advanceFrames = (frames: number) => {
      for (let i = 0; i < frames; i++)
        act(() => {
          vi.advanceTimersToNextFrame();
        });
    };

    // Presses inside the log, then moves the pointer to clientY.
    const dragTo = (clientY: number) => {
      const aether = setupAether(REGION);
      const { container } = renderLog();
      fireEvent.mouseDown(getLogDiv(container), { button: 0, clientY: 30 });
      fireEvent.mouseMove(window, { clientY, buttons: 1 });
      return aether;
    };

    it("should repeat the drag each frame while the pointer is above the log", () => {
      const { drag } = dragTo(-50);
      advanceFrames(3);
      expect(drag).toHaveBeenCalledTimes(4);
      expect(drag).toHaveBeenLastCalledWith({ x: 0, y: -50 });
    });

    it("should repeat the drag each frame while the pointer is below the log", () => {
      const { drag } = dragTo(550);
      advanceFrames(3);
      expect(drag).toHaveBeenCalledTimes(4);
      expect(drag).toHaveBeenLastCalledWith({ x: 0, y: 550 });
    });

    it("should send a drag inside the log once", () => {
      const { drag } = dragTo(100);
      advanceFrames(3);
      expect(drag).toHaveBeenCalledExactlyOnceWith({ x: 0, y: 100 });
    });

    it("should send the last pointer of a frame once", () => {
      const { drag } = dragTo(-50);
      fireEvent.mouseMove(window, { clientY: -60, buttons: 1 });
      advanceFrames(1);
      expect(drag.mock.calls).toEqual([[{ x: 0, y: -50 }], [{ x: 0, y: -60 }]]);
    });

    it("should stop repeating once the pointer comes back inside", () => {
      const { drag } = dragTo(-50);
      fireEvent.mouseMove(window, { clientY: 100, buttons: 1 });
      advanceFrames(3);
      expect(drag).toHaveBeenCalledTimes(2);
      expect(drag).toHaveBeenLastCalledWith({ x: 0, y: 100 });
    });

    it("should stop repeating on mouse up", () => {
      const { drag, release } = dragTo(-50);
      fireEvent.mouseUp(window);
      advanceFrames(2);
      expect(drag).toHaveBeenCalledOnce();
      expect(release).toHaveBeenCalledOnce();
    });

    it("should stop repeating when a move arrives with no button held", () => {
      const { drag, release } = dragTo(-50);
      fireEvent.mouseMove(window, { clientY: -60, buttons: 0 });
      advanceFrames(2);
      fireEvent.mouseMove(window, { clientY: 80, buttons: 1 });
      expect(drag).toHaveBeenCalledOnce();
      expect(release).toHaveBeenCalledOnce();
    });

    it("should stop repeating when the window loses focus", () => {
      const { drag, release } = dragTo(-50);
      fireEvent.blur(window);
      advanceFrames(2);
      expect(drag).toHaveBeenCalledOnce();
      expect(release).toHaveBeenCalledOnce();
    });
  });

  describe("jump", () => {
    const Jumper = (): ReactElement => {
      const { jump, status } = Log.useJump();
      return <button onClick={() => jump("previous")}>{`Jump ${status}`}</button>;
    };

    it("should send the jump to the worker", () => {
      const { jump } = setupAether({ empty: false });
      renderLog({ children: <Jumper />, search: { text: "err" } });
      fireEvent.click(screen.getByRole("button", { name: "Jump" }));
      expect(jump).toHaveBeenCalledWith("previous");
    });

    it("should not jump for a search with no pattern", () => {
      const { jump } = setupAether({ empty: false });
      renderLog({ children: <Jumper />, search: { text: "(", mode: "regex" } });
      fireEvent.click(screen.getByRole("button", { name: "Jump" }));
      expect(jump).not.toHaveBeenCalled();
    });

    it("should give children the status of the jump", () => {
      setupAether({ empty: false, jumpStatus: "none" });
      renderLog({ children: <Jumper /> });
      expect(screen.getByText("Jump none")).toBeDefined();
    });
  });

  describe("wheel events", () => {
    it("should send each wheel to the worker", () => {
      const { wheel } = setupAether({ empty: false });
      const { container } = renderLog();
      fireEvent.wheel(getLogDiv(container), { deltaY: -100 });
      fireEvent.wheel(getLogDiv(container), { deltaY: 100 });
      expect(wheel.mock.calls).toEqual([[-100], [100]]);
    });
  });

  describe("copy", () => {
    const SELECTED = { empty: false, selectionStart: 0 };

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

    it("should leave the copy event alone when the log has no lines", () => {
      setupAether({ ...SELECTED, selectionEnd: 0, empty: true });
      const { container } = renderLog();
      expect(fireEvent.copy(getLogDiv(container))).toBe(true);
    });

    it("should leave the clipboard alone when the selection is empty", async () => {
      const write = stubClipboard();
      setupAether({ ...SELECTED, selectionEnd: 1, selectionEmpty: true });
      const { container } = renderLog({ children: <Messages /> });
      await act(async () => {
        expect(fireEvent.copy(getLogDiv(container))).toBe(true);
      });
      expect(write).not.toHaveBeenCalled();
      expect(screen.queryByText(/to clipboard/)).toBeNull();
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

  describe("keys", () => {
    it("should select every entry on Ctrl+A", () => {
      const { selectAll } = setupAether({ empty: false });
      renderLog();
      pressCtrlA();
      expect(selectAll).toHaveBeenCalledOnce();
    });

    it("should clear the selection on Escape", () => {
      const { clearSelection } = setupAether({
        empty: false,
        selectionStart: 2,
        selectionEnd: 7,
      });
      renderLog();
      pressEscape();
      expect(clearSelection).toHaveBeenCalledOnce();
    });

    it("should leave Escape to other areas when nothing is selected", () => {
      const { clearSelection } = setupAether({ empty: false });
      const onEscape = vi.fn();
      render(
        <>
          <Shortcut.Handler command={Shortcut.CANCEL_COMMAND} onRun={onEscape} />
          <Log.Base />
        </>,
        { wrapper: Wrapper },
      );
      pressEscape();
      expect(clearSelection).not.toHaveBeenCalled();
      expect(onEscape).toHaveBeenCalledOnce();
    });

    it("should run undo and redo on their keys when given undoRedo", () => {
      setupAether({ empty: false });
      const undoRedo = { undo: vi.fn(), redo: vi.fn(), canUndo: true, canRedo: true };
      renderLog({ undoRedo });
      press({ code: "KeyZ", key: "z", ctrlKey: true });
      expect(undoRedo.undo).toHaveBeenCalledOnce();
      press({ code: "KeyZ", key: "Z", ctrlKey: true, shiftKey: true });
      expect(undoRedo.redo).toHaveBeenCalledOnce();
    });
  });
});
