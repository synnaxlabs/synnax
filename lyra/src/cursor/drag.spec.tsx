// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scheduler } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Cursor } from "@/cursor";
import { installPointerCapture, restorePointerCapture } from "@/cursor/testutil";

const Harness = (props: Cursor.UseDragProps): ReactElement => {
  const onPointerDown = Cursor.useDrag(props);
  return <div data-testid="target" onPointerDown={onPointerDown} />;
};

interface PointerInit {
  pointerId?: number;
  button?: number;
  isPrimary?: boolean;
  shiftKey?: boolean;
  x: number;
  y: number;
}

const DEFAULT_POINTER = { pointerId: 1, button: 0, isPrimary: true };

const pointerInit = ({ x, y, ...rest }: PointerInit) => ({
  ...DEFAULT_POINTER,
  ...rest,
  clientX: x,
  clientY: y,
});

describe("Cursor.useDrag", () => {
  let pointerCapture: ReturnType<typeof installPointerCapture>;

  beforeEach(() => {
    pointerCapture = installPointerCapture();
  });

  afterEach(() => {
    restorePointerCapture();
  });

  const renderTarget = (props: Cursor.UseDragProps): HTMLElement => {
    const c = render(<Harness {...props} />);
    return c.getByTestId("target");
  };

  // fireEvent returns false when a listener cancelled the event's default action.
  const down = (el: HTMLElement, init: PointerInit): boolean =>
    !fireEvent.pointerDown(el, pointerInit(init));
  const move = (init: PointerInit): void => {
    fireEvent.pointerMove(window, pointerInit(init));
  };
  const up = (init: PointerInit): void => {
    fireEvent.pointerUp(window, pointerInit(init));
  };
  const cancel = (init: PointerInit): void => {
    fireEvent.pointerCancel(window, pointerInit(init));
  };

  describe("activation guards", () => {
    it("should ignore a press from a non-primary button", () => {
      const onStart = vi.fn();
      const el = renderTarget({ onStart });
      down(el, { button: 2, x: 0, y: 0 });
      move({ x: 100, y: 100 });
      expect(onStart).not.toHaveBeenCalled();
    });

    it("should ignore a non-primary pointer", () => {
      const onStart = vi.fn();
      const el = renderTarget({ onStart });
      down(el, { isPrimary: false, x: 0, y: 0 });
      move({ x: 100, y: 100 });
      expect(onStart).not.toHaveBeenCalled();
    });
  });

  describe("activation threshold", () => {
    it("should not start a drag before the pointer moves past the threshold", () => {
      const onStart = vi.fn();
      const onMove = vi.fn();
      const el = renderTarget({ onStart, onMove });
      down(el, { x: 0, y: 0 });
      move({ x: 3, y: 0 });
      move({ x: 0, y: 3 });
      expect(onStart).not.toHaveBeenCalled();
      expect(onMove).not.toHaveBeenCalled();
    });

    it("should start a drag once the pointer moves past the threshold", () => {
      const onStart = vi.fn();
      const el = renderTarget({ onStart });
      down(el, { x: 0, y: 0 });
      move({ x: 5, y: 0 });
      expect(onStart).toHaveBeenCalledTimes(1);
    });

    it("should fire onStart exactly once across subsequent moves", () => {
      const onStart = vi.fn();
      const el = renderTarget({ onStart });
      down(el, { x: 0, y: 0 });
      move({ x: 10, y: 0 });
      move({ x: 20, y: 0 });
      move({ x: 30, y: 0 });
      expect(onStart).toHaveBeenCalledTimes(1);
    });

    it("should report the press location, element, and press event to onStart", () => {
      const onStart = vi.fn();
      const el = renderTarget({ onStart });
      down(el, { x: 40, y: 60, shiftKey: true });
      move({ x: 60, y: 60 });
      expect(onStart).toHaveBeenCalledWith(
        { x: 40, y: 60 },
        el,
        expect.objectContaining({ shiftKey: true }),
      );
    });
  });

  describe("movement", () => {
    it("should report a box spanning the press to the current location", async () => {
      const onMove = vi.fn();
      const el = renderTarget({ onMove });
      down(el, { x: 100, y: 100 });
      move({ x: 150, y: 130 });
      await scheduler.nextFrame();
      const b = onMove.mock.lastCall?.[0] as box.Box;
      expect(box.left(b)).toEqual(100);
      expect(box.top(b)).toEqual(100);
      expect(box.width(b)).toEqual(50);
      expect(box.height(b)).toEqual(30);
    });

    it("should coalesce moves in the same frame to the latest position", async () => {
      const onMove = vi.fn();
      const el = renderTarget({ onMove });
      down(el, { x: 0, y: 0 });
      move({ x: 10, y: 0 });
      move({ x: 20, y: 0 });
      move({ x: 30, y: 0 });
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(1);
      const b = onMove.mock.lastCall?.[0] as box.Box;
      expect(box.width(b)).toEqual(30);
    });

    it("should report the latest move once per frame", async () => {
      const onMove = vi.fn();
      const el = renderTarget({ onMove });
      down(el, { x: 0, y: 0 });
      move({ x: 10, y: 0 });
      await scheduler.nextFrame();
      move({ x: 20, y: 0 });
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(2);
    });

    it("should flush a pending move before the drag ends", async () => {
      const calls: string[] = [];
      const onMove = vi.fn((_: box.Box) => {
        calls.push("move");
      });
      const onEnd = vi.fn(() => {
        calls.push("end");
      });
      const el = renderTarget({ onMove, onEnd });
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      up({ x: 50, y: 0 });
      expect(onMove).toHaveBeenCalledTimes(1);
      const b = onMove.mock.lastCall?.[0];
      if (b == null) throw new Error("expected a flushed move");
      expect(box.width(b)).toEqual(50);
      expect(calls).toEqual(["move", "end"]);
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(1);
    });
  });

  describe("pointer identity", () => {
    it("should ignore moves from a different pointer", () => {
      const onStart = vi.fn();
      const onMove = vi.fn();
      const el = renderTarget({ onStart, onMove });
      down(el, { pointerId: 1, x: 0, y: 0 });
      move({ pointerId: 2, x: 100, y: 100 });
      expect(onStart).not.toHaveBeenCalled();
      expect(onMove).not.toHaveBeenCalled();
    });

    it("should ignore an up from a different pointer", () => {
      const onEnd = vi.fn();
      const el = renderTarget({ onEnd });
      down(el, { pointerId: 1, x: 0, y: 0 });
      move({ pointerId: 1, x: 50, y: 0 });
      up({ pointerId: 2, x: 50, y: 0 });
      expect(onEnd).not.toHaveBeenCalled();
    });
  });

  describe("pointer capture", () => {
    it("should capture the pointer to the element when the drag starts", () => {
      const el = renderTarget({});
      down(el, { pointerId: 7, x: 0, y: 0 });
      move({ pointerId: 7, x: 50, y: 0 });
      expect(pointerCapture.setPointerCapture).toHaveBeenCalledWith(7);
      expect(el.hasPointerCapture(7)).toBe(true);
    });

    it("should release the captured pointer when the drag ends", () => {
      const el = renderTarget({});
      down(el, { pointerId: 7, x: 0, y: 0 });
      move({ pointerId: 7, x: 50, y: 0 });
      up({ pointerId: 7, x: 50, y: 0 });
      expect(pointerCapture.releasePointerCapture).toHaveBeenCalledWith(7);
      expect(el.hasPointerCapture(7)).toBe(false);
    });

    it("should not capture the pointer for a press below the threshold", () => {
      const el = renderTarget({});
      down(el, { x: 0, y: 0 });
      move({ x: 2, y: 0 });
      up({ x: 2, y: 0 });
      expect(pointerCapture.setPointerCapture).not.toHaveBeenCalled();
    });
  });

  describe("termination", () => {
    it("should report the final box to onEnd on pointer up", () => {
      const onEnd = vi.fn();
      const el = renderTarget({ onEnd });
      down(el, { x: 100, y: 100 });
      move({ x: 200, y: 100 });
      up({ x: 220, y: 140 });
      expect(onEnd).toHaveBeenCalledTimes(1);
      const b = onEnd.mock.lastCall?.[0] as box.Box;
      expect(box.width(b)).toEqual(120);
      expect(box.height(b)).toEqual(40);
    });

    it("should end the drag on pointer cancel", () => {
      const onEnd = vi.fn();
      const el = renderTarget({ onEnd });
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      cancel({ x: 50, y: 0 });
      expect(onEnd).toHaveBeenCalledTimes(1);
      expect(pointerCapture.releasePointerCapture).toHaveBeenCalledWith(1);
    });

    it("should end a cancelled drag at the last move", () => {
      const onEnd = vi.fn();
      const el = renderTarget({ onEnd });
      down(el, { x: 10, y: 5 });
      move({ x: 30, y: 25 });
      cancel({ x: 0, y: 0 });
      expect(onEnd).toHaveBeenCalledWith(
        box.construct({ x: 10, y: 5 }, { x: 30, y: 25 }),
        expect.anything(),
      );
    });

    it("should not fire onEnd for a stationary click", () => {
      const onStart = vi.fn();
      const onEnd = vi.fn();
      const el = renderTarget({ onStart, onEnd });
      down(el, { x: 0, y: 0 });
      up({ x: 0, y: 0 });
      expect(onStart).not.toHaveBeenCalled();
      expect(onEnd).not.toHaveBeenCalled();
    });

    it("should not fire onEnd when the press never passes the threshold", () => {
      const onEnd = vi.fn();
      const el = renderTarget({ onEnd });
      down(el, { x: 0, y: 0 });
      move({ x: 2, y: 0 });
      up({ x: 2, y: 0 });
      expect(onEnd).not.toHaveBeenCalled();
    });
  });

  describe("onCancel", () => {
    const pressKey = (key: string): KeyboardEvent => {
      const e = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
      document.body.dispatchEvent(e);
      return e;
    };

    const start = (props: Cursor.UseDragProps = {}) => {
      const spies = { onMove: vi.fn(), onEnd: vi.fn(), onCancel: vi.fn() };
      const c = render(<Harness {...spies} {...props} />);
      down(c.getByTestId("target"), { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      return { ...spies, unmount: c.unmount };
    };

    it.each<[string, (unmount: () => void) => void]>([
      ["Escape", () => pressKey("Escape")],
      ["a lost pointer", () => cancel({ x: 50, y: 0 })],
      ["an unmount", (unmount) => unmount()],
    ])("should replace onEnd on %s, and end the drag", async (_, act) => {
      const { onMove, onEnd, onCancel, unmount } = start();
      act(unmount);
      expect(onCancel).toHaveBeenCalledTimes(1);
      move({ x: 80, y: 0 });
      up({ x: 80, y: 0 });
      await scheduler.nextFrame();
      // The move queued before the cancel is dropped too.
      expect(onMove).not.toHaveBeenCalled();
      expect(onEnd).not.toHaveBeenCalled();
      expect(onCancel).toHaveBeenCalledTimes(1);
    });

    it("should keep the capture after Escape, so the click stays on the element", () => {
      const el = renderTarget({ onCancel: vi.fn() });
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      pressKey("Escape");
      expect(el.hasPointerCapture(1)).toBe(true);
    });

    it("should keep Escape from every other listener", () => {
      const onKey = vi.fn();
      document.addEventListener("keydown", onKey);
      start();
      const e = pressKey("Escape");
      document.removeEventListener("keydown", onKey);
      expect(e.defaultPrevented).toBe(true);
      expect(onKey).not.toHaveBeenCalled();
    });

    it("should leave other keys, and Escape before the drag starts, alone", () => {
      const onCancel = vi.fn();
      const el = renderTarget({ onCancel });
      down(el, { x: 0, y: 0 });
      expect(pressKey("Escape").defaultPrevented).toBe(false);
      move({ x: 50, y: 0 });
      expect(pressKey("a").defaultPrevented).toBe(false);
      expect(onCancel).not.toHaveBeenCalled();
    });

    it("should not fire after the drag ends", () => {
      const { onEnd, onCancel, unmount } = start();
      up({ x: 50, y: 0 });
      expect(pressKey("Escape").defaultPrevented).toBe(false);
      unmount();
      expect(onEnd).toHaveBeenCalledTimes(1);
      expect(onCancel).not.toHaveBeenCalled();
    });

    it("should leave Escape and an unmount alone when it is absent", () => {
      const { onEnd, unmount } = start({ onCancel: undefined });
      expect(pressKey("Escape").defaultPrevented).toBe(false);
      unmount();
      up({ x: 50, y: 0 });
      expect(onEnd).toHaveBeenCalledTimes(1);
    });
  });

  describe("preventDefault", () => {
    it("should leave the press's default action alone by default", () => {
      const el = renderTarget({});
      expect(down(el, { x: 0, y: 0 })).toBe(false);
    });

    it("should cancel the press's default action when asked", () => {
      const el = renderTarget({ preventDefault: true });
      expect(down(el, { x: 0, y: 0 })).toBe(true);
    });

    it("should not cancel a press it ignores", () => {
      const el = renderTarget({ preventDefault: true });
      expect(down(el, { button: 2, x: 0, y: 0 })).toBe(false);
    });
  });

  describe("listener teardown", () => {
    it("should stop reporting moves after the drag ends", () => {
      const onMove = vi.fn();
      const el = renderTarget({ onMove });
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      up({ x: 50, y: 0 });
      onMove.mockClear();
      move({ x: 100, y: 0 });
      expect(onMove).not.toHaveBeenCalled();
    });

    it("should detach window listeners even when the press stays a click", () => {
      const onMove = vi.fn();
      const el = renderTarget({ onMove });
      down(el, { x: 0, y: 0 });
      up({ x: 0, y: 0 });
      move({ x: 100, y: 0 });
      expect(onMove).not.toHaveBeenCalled();
    });
  });

  describe("drag scope", () => {
    const renderInScope = (
      props: Cursor.UseDragProps,
      scope: Cursor.DragListener,
    ): HTMLElement => {
      const c = render(
        <Cursor.DragScope {...scope}>
          <Harness {...props} />
        </Cursor.DragScope>,
      );
      return c.getByTestId("target");
    };

    it("should tell the scope when a drag starts and when it ends", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const el = renderInScope({}, scope);
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      expect(scope.onStart).toHaveBeenCalledTimes(1);
      expect(scope.onEnd).not.toHaveBeenCalled();
      up({ x: 50, y: 0 });
      expect(scope.onEnd).toHaveBeenCalledTimes(1);
    });

    it("should tell the scope when a drag cancels", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const el = renderInScope({}, scope);
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      cancel({ x: 50, y: 0 });
      expect(scope.onEnd).toHaveBeenCalledTimes(1);
    });

    it("should tell the scope once when Escape cancels a drag", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const el = renderInScope({ onCancel: vi.fn() }, scope);
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      fireEvent.keyDown(document.body, { key: "Escape" });
      up({ x: 50, y: 0 });
      expect(scope.onEnd).toHaveBeenCalledTimes(1);
    });

    describe("when a callback throws", () => {
      const fail = () =>
        vi.fn(() => {
          throw new Error("no longer cached");
        });
      const onError = vi.fn((e: ErrorEvent) => e.preventDefault());

      beforeEach(() => {
        onError.mockClear();
        window.addEventListener("error", onError);
      });

      afterEach(() => window.removeEventListener("error", onError));

      it("should end the drag on pointer up after the last move throws", async () => {
        const scope = { onStart: vi.fn(), onEnd: vi.fn() };
        const onMove = fail();
        const onEnd = vi.fn();
        const el = renderInScope({ onMove, onEnd }, scope);
        down(el, { x: 0, y: 0 });
        move({ x: 50, y: 0 });
        up({ x: 50, y: 0 });
        move({ x: 80, y: 0 });
        await scheduler.nextFrame();
        expect(onError).toHaveBeenCalledTimes(1);
        expect(onMove).toHaveBeenCalledTimes(1);
        expect(onEnd).toHaveBeenCalledTimes(1);
        expect(scope.onEnd).toHaveBeenCalledTimes(1);
      });

      it("should tell the scope that the drag ended after onCancel throws", () => {
        const scope = { onStart: vi.fn(), onEnd: vi.fn() };
        const el = renderInScope({ onCancel: fail() }, scope);
        down(el, { x: 0, y: 0 });
        move({ x: 50, y: 0 });
        fireEvent.keyDown(document.body, { key: "Escape" });
        expect(onError).toHaveBeenCalledTimes(1);
        expect(scope.onEnd).toHaveBeenCalledTimes(1);
      });
    });

    it("should tell the scope nothing about a click", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const el = renderInScope({}, scope);
      down(el, { x: 0, y: 0 });
      up({ x: 0, y: 0 });
      expect(scope.onStart).not.toHaveBeenCalled();
      expect(scope.onEnd).not.toHaveBeenCalled();
    });

    it("should hold the drag's own start and end inside the scope's", () => {
      const calls: string[] = [];
      const el = renderInScope(
        { onStart: () => calls.push("start"), onEnd: () => calls.push("end") },
        {
          onStart: () => calls.push("scope start"),
          onEnd: () => calls.push("scope end"),
        },
      );
      down(el, { x: 0, y: 0 });
      move({ x: 50, y: 0 });
      up({ x: 50, y: 0 });
      expect(calls).toEqual(["scope start", "start", "end", "scope end"]);
    });
  });
});
