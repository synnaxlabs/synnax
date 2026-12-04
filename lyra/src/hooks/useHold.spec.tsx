// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import {
  act,
  fireEvent,
  render,
  renderHook,
  type RenderResult,
} from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useRef } from "react";
import { createPortal } from "react-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { useHold, type UseHoldProps } from "@/hooks";

const Host = (props: UseHoldProps<HTMLButtonElement>): ReactElement => {
  const hold = useHold(props);
  return (
    <button
      aria-pressed={hold.pressed}
      onClick={hold.onClick}
      onMouseDown={hold.onMouseDown}
      onKeyDown={hold.onKeyDown}
      onKeyUp={hold.onKeyUp}
    >
      <span>{hold.delay.milliseconds}</span>
    </button>
  );
};

// Starts and ends a hold the way a shortcut does: away from the target button.
const ShortcutHost = (props: UseHoldProps<HTMLButtonElement>): ReactElement => {
  const hold = useHold(props);
  const ref = useRef<HTMLButtonElement>(null);
  return (
    <>
      <button ref={ref} aria-pressed={hold.pressed} onClick={hold.onClick}>
        target
      </button>
      <button onClick={() => hold.press(() => ref.current?.click())}>press</button>
      <button onClick={hold.release}>release</button>
    </>
  );
};

const Frame = ({ children }: PropsWithChildren): ReactElement => {
  const hold = useHold<HTMLDivElement>({});
  return (
    <div role="group" aria-pressed={hold.pressed} onMouseDown={hold.onMouseDown}>
      {children}
    </div>
  );
};

const renderHold = (
  props: UseHoldProps<HTMLButtonElement> = {},
): RenderResult & { button: HTMLElement } => {
  const result = render(<Host {...props} />);
  return { ...result, button: result.getByRole("button") };
};

const DELAY = TimeSpan.milliseconds(500);

const pressed = (button: HTMLElement): boolean =>
  button.getAttribute("aria-pressed") === "true";

// The hold's own release is a state update outside any event, so act flushes it.
const advance = (ms: number): void => {
  act(() => {
    vi.advanceTimersByTime(ms);
  });
};

describe("useHold", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  describe("without a delay", () => {
    it("should pass a click straight through", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick });
      fireEvent.click(button);
      expect(onClick).toHaveBeenCalledOnce();
      expect(button.textContent).toBe("0");
    });

    it("should still track a primary press", () => {
      const { button } = renderHold();
      fireEvent.mouseDown(button);
      expect(pressed(button)).toBe(true);
      fireEvent.mouseUp(document);
      expect(pressed(button)).toBe(false);
    });
  });

  describe("delay", () => {
    it("should keep the same TimeSpan across equal crude values", () => {
      const initialProps: UseHoldProps<HTMLElement> = {
        onClickDelay: TimeSpan.milliseconds(500),
      };
      const { result, rerender } = renderHook(useHold, { initialProps });
      const first = result.current.delay;
      rerender({ onClickDelay: TimeSpan.milliseconds(500) });
      expect(result.current.delay).toBe(first);
      rerender({ onClickDelay: TimeSpan.milliseconds(500) });
      expect(result.current.delay).toBe(first);
      rerender({ onClickDelay: DELAY.valueOf() });
      expect(result.current.delay).toBe(first);
      rerender({ onClickDelay: TimeSpan.milliseconds(501) });
      expect(result.current.delay).not.toBe(first);
      expect(result.current.delay.milliseconds).toBe(501);
    });
  });

  describe("with a delay", () => {
    it("should swallow a plain click", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.click(button);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should fire with the press once it is held for the delay", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      advance(499);
      expect(onClick).not.toHaveBeenCalled();
      advance(1);
      expect(onClick).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ type: "mousedown" }),
      );
    });

    it("should cancel on a release before the delay", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      fireEvent.mouseUp(document);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
      expect(pressed(button)).toBe(false);
    });

    it("should release itself when the hold fires", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      advance(500);
      expect(onClick).toHaveBeenCalledOnce();
      expect(pressed(button)).toBe(false);
      fireEvent.mouseUp(document);
      advance(1000);
      expect(onClick).toHaveBeenCalledOnce();
    });

    it("should fire the onClick current when the delay elapses", () => {
      const stale = vi.fn();
      const fresh = vi.fn();
      const { button, rerender } = renderHold({ onClick: stale, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      rerender(<Host onClick={fresh} onClickDelay={DELAY} />);
      advance(500);
      expect(stale).not.toHaveBeenCalled();
      expect(fresh).toHaveBeenCalledOnce();
    });

    it("should restart the hold on a second press", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      advance(400);
      fireEvent.mouseDown(button);
      advance(400);
      expect(onClick).not.toHaveBeenCalled();
      advance(100);
      expect(onClick).toHaveBeenCalledOnce();
    });
  });

  it("should forward onMouseDown for every button", () => {
    const onMouseDown = vi.fn();
    const { button } = renderHold({ onMouseDown });
    fireEvent.mouseDown(button, { button: 2 });
    expect(onMouseDown).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({ button: 2 }),
    );
  });

  it("should ignore a secondary-button press", () => {
    const onClick = vi.fn();
    const { button } = renderHold({ onClick, onClickDelay: DELAY });
    fireEvent.mouseDown(button, { button: 2 });
    expect(pressed(button)).toBe(false);
    advance(1000);
    expect(onClick).not.toHaveBeenCalled();
  });

  describe("cleanup", () => {
    it("should cancel the hold on unmount", () => {
      const onClick = vi.fn();
      const { button, unmount } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      unmount();
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should cancel the hold when disabled mid-press", () => {
      const onClick = vi.fn();
      const { button, rerender } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      rerender(<Host onClick={onClick} onClickDelay={DELAY} disabled />);
      expect(pressed(button)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should ignore a press while disabled", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY, disabled: true });
      fireEvent.mouseDown(button);
      expect(pressed(button)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should release the hold when the window blurs", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      fireEvent.blur(window);
      expect(pressed(button)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should release the hold when a drag starts", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.mouseDown(button);
      fireEvent.dragStart(document);
      expect(pressed(button)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });
  });

  describe("keyboard", () => {
    it.each([" ", "Enter"])("should mark %j and clear it on keyup", (key) => {
      const { button } = renderHold();
      fireEvent.keyDown(button, { key });
      expect(pressed(button)).toBe(true);
      fireEvent.keyUp(button, { key });
      expect(pressed(button)).toBe(false);
    });

    it("should ignore other keys", () => {
      const { button } = renderHold();
      fireEvent.keyDown(button, { key: "a" });
      expect(pressed(button)).toBe(false);
    });

    it("should ignore a prevented keydown", () => {
      const { button } = renderHold();
      const e = new KeyboardEvent("keydown", {
        key: " ",
        bubbles: true,
        cancelable: true,
      });
      e.preventDefault();
      fireEvent(button, e);
      expect(pressed(button)).toBe(false);
    });

    it("should ignore a keydown from a nested target", () => {
      const { button } = renderHold();
      fireEvent.keyDown(button.firstElementChild ?? button, { key: " " });
      expect(pressed(button)).toBe(false);
    });

    it("should not mark a delayed control", () => {
      const onClick = vi.fn();
      const { button } = renderHold({ onClick, onClickDelay: DELAY });
      fireEvent.keyDown(button, { key: " " });
      expect(pressed(button)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should not mark a disabled control", () => {
      const { button } = renderHold({ disabled: true });
      fireEvent.keyDown(button, { key: " " });
      expect(pressed(button)).toBe(false);
    });
  });

  describe("press", () => {
    const renderShortcut = (props: UseHoldProps<HTMLButtonElement>) => {
      const c = render(<ShortcutHost {...props} />);
      return { ...c, target: c.getByText("target") };
    };

    it("should click through onClick once held for the delay", () => {
      const onClick = vi.fn();
      const c = renderShortcut({ onClick, onClickDelay: DELAY });
      fireEvent.click(c.getByText("press"));
      expect(pressed(c.target)).toBe(true);
      advance(499);
      expect(onClick).not.toHaveBeenCalled();
      advance(1);
      expect(onClick).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({ type: "click", target: c.target }),
      );
      expect(pressed(c.target)).toBe(false);
    });

    it("should cancel on a release before the delay", () => {
      const onClick = vi.fn();
      const c = renderShortcut({ onClick, onClickDelay: DELAY });
      fireEvent.click(c.getByText("press"));
      fireEvent.click(c.getByText("release"));
      expect(pressed(c.target)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });

    it("should swallow a plain click after a press fires", () => {
      const onClick = vi.fn();
      const c = renderShortcut({ onClick, onClickDelay: DELAY });
      fireEvent.click(c.getByText("press"));
      advance(500);
      fireEvent.click(c.target);
      expect(onClick).toHaveBeenCalledOnce();
    });

    it("should do nothing without a delay or while disabled", () => {
      const onClick = vi.fn();
      const c = renderShortcut({ onClick });
      fireEvent.click(c.getByText("press"));
      expect(pressed(c.target)).toBe(false);
      c.rerender(<ShortcutHost onClick={onClick} onClickDelay={DELAY} disabled />);
      fireEvent.click(c.getByText("press"));
      expect(pressed(c.target)).toBe(false);
      advance(1000);
      expect(onClick).not.toHaveBeenCalled();
    });
  });

  describe("ownership", () => {
    it("should track a press on a plain child", () => {
      const c = render(
        <Frame>
          <span>label</span>
        </Frame>,
      );
      fireEvent.mouseDown(c.getByText("label"));
      expect(pressed(c.getByRole("group"))).toBe(true);
    });

    it("should ignore a press on a nested control", () => {
      const c = render(
        <Frame>
          <button>nested</button>
        </Frame>,
      );
      fireEvent.mouseDown(c.getByText("nested"));
      expect(pressed(c.getByRole("group"))).toBe(false);
    });

    it("should ignore a press that bubbles up from a portal", () => {
      const c = render(
        <Frame>{createPortal(<span>portaled</span>, document.body)}</Frame>,
      );
      fireEvent.mouseDown(c.getByText("portaled"));
      expect(pressed(c.getByRole("group"))).toBe(false);
    });
  });
});
