// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scheduler } from "@synnaxlabs/x";
import { fireEvent, render } from "@testing-library/react";
import { type ReactElement, useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Cursor } from "@/cursor";
import { installPointerCapture, restorePointerCapture } from "@/cursor/testutil";

type VirtualProps = Omit<Cursor.UseVirtualDragProps, "ref">;

const Harness = (props: VirtualProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  Cursor.useVirtualDrag({ ...props, ref });
  return (
    <div data-testid="target" ref={ref}>
      <span data-testid="child" />
    </div>
  );
};

const DEFAULT_POINTER = { pointerId: 1, button: 0, isPrimary: true };

const pointerInit = (x: number, y: number, overrides: object = {}) => ({
  ...DEFAULT_POINTER,
  ...overrides,
  clientX: x,
  clientY: y,
});

describe("Cursor.useVirtualDrag", () => {
  let pointerCapture: ReturnType<typeof installPointerCapture>;

  beforeEach(() => {
    pointerCapture = installPointerCapture();
  });

  afterEach(() => {
    restorePointerCapture();
  });

  const renderTarget = (
    props: VirtualProps,
  ): {
    el: HTMLElement;
    child: HTMLElement;
    unmount: () => void;
    rerender: (props: VirtualProps) => void;
  } => {
    const c = render(<Harness {...props} />);
    return {
      el: c.getByTestId("target"),
      child: c.getByTestId("child"),
      unmount: c.unmount,
      rerender: (next) => c.rerender(<Harness {...next} />),
    };
  };

  const down = (el: HTMLElement, x: number, y: number, overrides?: object): void => {
    fireEvent.pointerDown(el, pointerInit(x, y, overrides));
  };
  const move = (el: HTMLElement, x: number, y: number): void => {
    fireEvent.pointerMove(el, pointerInit(x, y));
  };
  const up = (el: HTMLElement, x: number, y: number, overrides?: object): void => {
    fireEvent.pointerUp(el, pointerInit(x, y, overrides));
  };

  it("should activate immediately on press with no threshold", () => {
    const onStart = vi.fn();
    const { el } = renderTarget({ onStart });
    down(el, 10, 20, { shiftKey: true });
    expect(onStart).toHaveBeenCalledWith(
      { x: 10, y: 20 },
      el,
      expect.objectContaining({ shiftKey: true }),
    );
  });

  describe("activation guards", () => {
    it("should ignore a press from a non-primary button", () => {
      const onStart = vi.fn();
      const { el } = renderTarget({ onStart });
      down(el, 0, 0, { button: 2 });
      expect(onStart).not.toHaveBeenCalled();
      expect(pointerCapture.setPointerCapture).not.toHaveBeenCalled();
    });

    it("should ignore a non-primary pointer", () => {
      const onStart = vi.fn();
      const { el } = renderTarget({ onStart });
      down(el, 0, 0, { isPrimary: false });
      expect(onStart).not.toHaveBeenCalled();
    });

    it("should start on a press on a child", () => {
      const onStart = vi.fn();
      const { el, child } = renderTarget({ onStart });
      down(child, 0, 0);
      expect(onStart).toHaveBeenCalledOnce();
      expect(el.hasPointerCapture(1)).toBe(true);
    });

    it("should leave a press on a child alone when targetMustBeElement is set", () => {
      const onStart = vi.fn();
      const { el, child } = renderTarget({ onStart, targetMustBeElement: true });
      down(child, 0, 0);
      expect(onStart).not.toHaveBeenCalled();
      expect(pointerCapture.setPointerCapture).not.toHaveBeenCalled();
      down(el, 0, 0);
      expect(onStart).toHaveBeenCalledOnce();
    });

    it("should start on each button listed in buttons", () => {
      const onStart = vi.fn();
      const { el } = renderTarget({ onStart, buttons: [1, 2] });
      down(el, 0, 0, { button: 0 });
      expect(onStart).not.toHaveBeenCalled();
      down(el, 0, 0, { button: 2 });
      expect(onStart).toHaveBeenCalledTimes(1);
      expect(onStart.mock.lastCall?.[2]).toMatchObject({ button: 2 });
    });
  });

  describe("pointer identity", () => {
    it("should ignore moves from a different pointer", () => {
      const onMove = vi.fn();
      const { el } = renderTarget({ onMove });
      down(el, 0, 0, { pointerId: 1 });
      move(el, 50, 0);
      onMove.mockClear();
      fireEvent.pointerMove(el, pointerInit(100, 0, { pointerId: 2 }));
      expect(onMove).not.toHaveBeenCalled();
    });

    it("should ignore an up from a different pointer and still end on the real up", () => {
      const onEnd = vi.fn();
      const { el } = renderTarget({ onEnd });
      down(el, 0, 0, { pointerId: 1 });
      up(el, 10, 0, { pointerId: 2 });
      expect(onEnd).not.toHaveBeenCalled();
      up(el, 20, 0, { pointerId: 1 });
      expect(onEnd).toHaveBeenCalledTimes(1);
    });
  });

  it("should capture the pointer to the element on press", () => {
    const { el } = renderTarget({});
    down(el, 0, 0, { pointerId: 9 });
    expect(pointerCapture.setPointerCapture).toHaveBeenCalledWith(9);
    expect(el.hasPointerCapture(9)).toBe(true);
  });

  it("should report a box spanning the press to the current location on move", async () => {
    const onMove = vi.fn();
    const { el } = renderTarget({ onMove });
    down(el, 100, 100);
    move(el, 160, 140);
    await scheduler.nextFrame();
    const b = onMove.mock.lastCall?.[0] as box.Box;
    expect(box.left(b)).toEqual(100);
    expect(box.top(b)).toEqual(100);
    expect(box.width(b)).toEqual(60);
    expect(box.height(b)).toEqual(40);
  });

  describe("merging moves", () => {
    it("should call onMove once per frame with the latest move", async () => {
      const onMove = vi.fn();
      const { el } = renderTarget({ onMove });
      down(el, 0, 0);
      for (let x = 1; x <= 10; x++) move(el, x * 10, 0);
      expect(onMove).not.toHaveBeenCalled();
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(1);
      expect(box.width(onMove.mock.lastCall?.[0] as box.Box)).toEqual(100);
      move(el, 120, 0);
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(2);
    });

    it("should call onMove with the pending move before onEnd on up", async () => {
      const calls: string[] = [];
      const onMove = vi.fn((b: box.Box) => calls.push(`move ${box.width(b)}`));
      const onEnd = vi.fn((b: box.Box) => calls.push(`end ${box.width(b)}`));
      const { el } = renderTarget({ onMove, onEnd });
      down(el, 0, 0);
      move(el, 40, 0);
      up(el, 50, 0);
      expect(calls).toEqual(["move 40", "end 50"]);
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(1);
    });

    it("should call onMove with the pending move before onEnd on cancel", async () => {
      const calls: string[] = [];
      const onMove = vi.fn((b: box.Box) => calls.push(`move ${box.width(b)}`));
      const onEnd = vi.fn((b: box.Box) => calls.push(`end ${box.width(b)}`));
      const { el } = renderTarget({ onMove, onEnd });
      down(el, 0, 0);
      move(el, 40, 0);
      fireEvent.pointerCancel(el, pointerInit(0, 0));
      expect(calls).toEqual(["move 40", "end 40"]);
      await scheduler.nextFrame();
      expect(onMove).toHaveBeenCalledTimes(1);
    });

    it("should drop a pending move when the element unmounts", async () => {
      const onMove = vi.fn();
      const { el, unmount } = renderTarget({ onMove });
      down(el, 0, 0);
      move(el, 40, 0);
      unmount();
      await scheduler.nextFrame();
      expect(onMove).not.toHaveBeenCalled();
    });
  });

  it("should report the final box to onEnd on pointer up", () => {
    const onEnd = vi.fn();
    const { el } = renderTarget({ onEnd });
    down(el, 0, 0);
    move(el, 30, 30);
    up(el, 50, 80);
    expect(onEnd).toHaveBeenCalledTimes(1);
    const b = onEnd.mock.lastCall?.[0] as box.Box;
    expect(box.width(b)).toEqual(50);
    expect(box.height(b)).toEqual(80);
  });

  it("should release the captured pointer on pointer up", () => {
    const { el } = renderTarget({});
    down(el, 0, 0, { pointerId: 9 });
    up(el, 10, 10, { pointerId: 9 });
    expect(pointerCapture.releasePointerCapture).toHaveBeenCalledWith(9);
    expect(el.hasPointerCapture(9)).toBe(false);
  });

  it("should stop reporting moves after the gesture ends", () => {
    const onMove = vi.fn();
    const { el } = renderTarget({ onMove });
    down(el, 0, 0);
    move(el, 20, 0);
    up(el, 20, 0);
    onMove.mockClear();
    move(el, 40, 0);
    expect(onMove).not.toHaveBeenCalled();
  });

  it("should end the gesture on pointer cancel", () => {
    const onEnd = vi.fn();
    const onMove = vi.fn();
    const { el } = renderTarget({ onEnd, onMove });
    down(el, 0, 0);
    fireEvent.pointerCancel(el, pointerInit(10, 0));
    expect(onEnd).toHaveBeenCalledTimes(1);
    expect(el.hasPointerCapture(DEFAULT_POINTER.pointerId)).toBe(false);
    move(el, 50, 0);
    expect(onMove).not.toHaveBeenCalled();
  });

  it("should end a canceled gesture at the last move", () => {
    const onEnd = vi.fn();
    const { el } = renderTarget({ onEnd });
    down(el, 10, 5);
    move(el, 30, 25);
    fireEvent.pointerCancel(el, pointerInit(0, 0));
    expect(onEnd).toHaveBeenCalledWith(
      box.construct({ x: 10, y: 5 }, { x: 30, y: 25 }),
      expect.anything(),
    );
  });

  it("should end a canceled gesture with no moves at the start", () => {
    const onEnd = vi.fn();
    const { el } = renderTarget({ onEnd });
    down(el, 10, 5);
    fireEvent.pointerCancel(el, pointerInit(0, 0));
    expect(onEnd).toHaveBeenCalledWith(
      box.construct({ x: 10, y: 5 }, { x: 10, y: 5 }),
      expect.anything(),
    );
  });

  it("should end the gesture only once", () => {
    const onEnd = vi.fn();
    const { el } = renderTarget({ onEnd });
    down(el, 0, 0);
    up(el, 10, 0);
    up(el, 20, 0);
    expect(onEnd).toHaveBeenCalledTimes(1);
  });

  it("should end an active gesture after the callbacks change", () => {
    const onEnd = vi.fn();
    const { el, rerender } = renderTarget({ onEnd: vi.fn() });
    down(el, 0, 0);
    rerender({ onEnd });
    up(el, 10, 0);
    expect(onEnd).toHaveBeenCalledTimes(1);
  });

  it("should detach the pointerup listener on unmount during a gesture", () => {
    const onEnd = vi.fn();
    const { el, unmount } = renderTarget({ onEnd });
    down(el, 0, 0);
    unmount();
    up(el, 10, 0);
    expect(onEnd).not.toHaveBeenCalled();
  });

  it("should detach the pointerdown listener on unmount", () => {
    const onStart = vi.fn();
    const { el, unmount } = renderTarget({ onStart });
    unmount();
    down(el, 0, 0);
    expect(onStart).not.toHaveBeenCalled();
  });

  describe("drag scope", () => {
    const renderInScope = (
      props: VirtualProps,
      scope: Cursor.DragListener,
    ): { el: HTMLElement; unmount: () => void } => {
      const c = render(
        <Cursor.DragScope {...scope}>
          <Harness {...props} />
        </Cursor.DragScope>,
      );
      return { el: c.getByTestId("target"), unmount: c.unmount };
    };

    it("should tell the scope when a press starts and when it ends", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const { el } = renderInScope({}, scope);
      down(el, 0, 0);
      expect(scope.onStart).toHaveBeenCalledTimes(1);
      move(el, 20, 0);
      expect(scope.onEnd).not.toHaveBeenCalled();
      up(el, 20, 0);
      expect(scope.onEnd).toHaveBeenCalledTimes(1);
    });

    it("should hold the drag's own start and end inside the scope's", () => {
      const calls: string[] = [];
      const { el } = renderInScope(
        { onStart: () => calls.push("start"), onEnd: () => calls.push("end") },
        {
          onStart: () => calls.push("scope start"),
          onEnd: () => calls.push("scope end"),
        },
      );
      down(el, 0, 0);
      up(el, 20, 0);
      expect(calls).toEqual(["scope start", "start", "end", "scope end"]);
    });

    it("should end the scope's drag when the element unmounts during a press", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const { el, unmount } = renderInScope({}, scope);
      down(el, 0, 0);
      unmount();
      expect(scope.onEnd).toHaveBeenCalledTimes(1);
    });

    it("should tell the scope nothing when the element unmounts with no press", () => {
      const scope = { onStart: vi.fn(), onEnd: vi.fn() };
      const { unmount } = renderInScope({}, scope);
      unmount();
      expect(scope.onEnd).not.toHaveBeenCalled();
    });
  });
});
