// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { mockBoundingClientRect } from "@synnaxlabs/lyra/testutil";
import { type bounds, box, location, xy } from "@synnaxlabs/x";
import { act, fireEvent, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement, RefObject } from "react";
import {
  afterEach,
  assert,
  beforeEach,
  describe,
  expect,
  it,
  type Mock,
  onTestFinished,
  vi,
} from "vitest";

import { Viewport } from "@/viewport";

const Wrapper = ({ children }: PropsWithChildren): ReactElement => <>{children}</>;

const CANVAS = box.construct(0, 0, 100, 100);
// Mirrors the hook's default `initial`. It is top-left rooted, unlike the bottom-left
// rooted box.DECIMAL that a zoom reset installs.
const DEFAULT_VIEWPORT = box.construct(0, 0, 1, 1, location.TOP_LEFT);

// Each pointer event names the keys held during it.
interface Held {
  shiftKey?: boolean;
  altKey?: boolean;
  ctrlKey?: boolean;
}

const SHIFT: Held = { shiftKey: true };
const ALT: Held = { altKey: true };
const CONTROL: Held = { ctrlKey: true };

const LEFT_BUTTON = 0;
const MIDDLE = { button: 1 };
const RIGHT = { button: 2 };

interface Handle {
  canvas: HTMLDivElement;
  measure: Mock<typeof HTMLElement.prototype.getBoundingClientRect>;
  onChange: Mock<Viewport.UseHandler>;
  result: { current: Viewport.UseReturn };
  rerender: (props: Viewport.UseProps) => void;
  ref: RefObject<Viewport.UseRefValue | undefined>;
}

const canvases: HTMLElement[] = [];

// A drag sends its moves once per frame, so each move below runs the next frame.
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
});

afterEach(() => {
  vi.useRealTimers();
  canvases.forEach((c) => c.remove());
  canvases.length = 0;
});

const setup = (props: Viewport.UseProps = {}, canvasBox: box.Box = CANVAS): Handle => {
  const onChange = vi.fn<Viewport.UseHandler>();
  const ref: RefObject<Viewport.UseRefValue | undefined> = { current: undefined };
  const canvas = document.createElement("div");
  const measure = mockBoundingClientRect(
    box.top(canvasBox),
    box.left(canvasBox),
    box.width(canvasBox),
    box.height(canvasBox),
  );
  canvas.getBoundingClientRect = measure;
  document.body.appendChild(canvas);
  canvases.push(canvas);
  const { result, rerender } = renderHook(
    (p: Viewport.UseProps) => {
      const value = Viewport.use({ onChange, ref, ...p });
      // The canvas binds its drag listener in an effect, so it takes the element as a
      // rendered canvas does: before the effects run.
      value.ref.current = canvas;
      return value;
    },
    { wrapper: Wrapper, initialProps: props },
  );
  return { canvas, measure, onChange, result, rerender, ref };
};

const lastEvent = (onChange: Mock<Viewport.UseHandler>): Viewport.UseEvent => {
  const call = onChange.mock.lastCall;
  assert(call != null, "expected onChange to have been called");
  return call[0];
};

const client = ({ x, y }: xy.XY) => ({ clientX: x, clientY: y });

// A move has no button of its own, as PointerEvent.button reports it.
const NO_BUTTON = -1;

const pointer = (at: xy.XY, button: number, held: Held) => ({
  pointerId: 1,
  isPrimary: true,
  button,
  ...client(at),
  ...held,
});

const press = (canvas: HTMLElement, at: xy.XY, button = LEFT_BUTTON, held: Held = {}) =>
  fireEvent.pointerDown(canvas, pointer(at, button, held));

// The canvas captures the pointer of a drag, so each move goes to the canvas.
const move = (canvas: HTMLElement, to: xy.XY, held: Held = {}): void => {
  fireEvent.pointerMove(canvas, pointer(to, NO_BUTTON, held));
  act(() => {
    vi.advanceTimersToNextFrame();
  });
};

const release = (
  canvas: HTMLElement,
  at: xy.XY,
  button = LEFT_BUTTON,
  held: Held = {},
) => fireEvent.pointerUp(canvas, pointer(at, button, held));

interface DragOptions {
  button?: number;
  held?: Held;
}

const drag = (
  canvas: HTMLElement,
  from: xy.XY,
  to: xy.XY,
  { button, held = {} }: DragOptions = {},
) => {
  press(canvas, from, button, held);
  move(canvas, to, held);
  release(canvas, to, button, held);
};

// The hook never returns its viewport. A cancel echoes the current viewport back
// through onChange untouched, which is the only way to read it.
const readViewport = ({ result, onChange }: Handle): box.Box => {
  act(() => result.current.cancel());
  return lastEvent(onChange).box;
};

describe("viewport/use", () => {
  describe("mode resolution", () => {
    it("should treat a bare left drag as a zoom", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      expect(lastEvent(h.onChange).mode).toEqual("zoom");
    });

    it("should treat a left drag with Shift as a pan", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: SHIFT });
      expect(lastEvent(h.onChange).mode).toEqual("pan");
    });

    it("should treat a middle mouse drag as a pan", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, MIDDLE);
      expect(lastEvent(h.onChange).mode).toEqual("pan");
    });

    it("should treat a left drag with Alt as a select", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(lastEvent(h.onChange).mode).toEqual("select");
    });

    it("should treat a left drag with Control as a zoom reset", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: CONTROL });
      expect(lastEvent(h.onChange).mode).toEqual("zoomReset");
    });

    it("should report a cancel", () => {
      const h = setup();
      act(() => h.result.current.cancel());
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
    });

    it("should commit the mode held at release, not at press", () => {
      const h = setup();
      press(h.canvas, { x: 20, y: 20 });
      move(h.canvas, { x: 80, y: 80 });
      // The in-flight drag keeps previewing the zoom it started as.
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, SHIFT);
      expect(lastEvent(h.onChange).mode).toEqual("pan");
    });

    it("should start a bare left drag in the first mode of the gestures", () => {
      const h = setup({ gestures: Viewport.PAN_GESTURES });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      expect(lastEvent(h.onChange).mode).toEqual("pan");
    });

    it("should honor the select gestures", () => {
      const h = setup({ gestures: Viewport.SELECT_GESTURES });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      expect(lastEvent(h.onChange).mode).toEqual("select");
    });
  });

  describe("zoom", () => {
    it("should map the dragged rectangle into the viewport", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      const { box: b, stage } = lastEvent(h.onChange);
      expect(stage).toEqual("end");
      expect(box.left(b)).toBeCloseTo(0.2);
      expect(box.right(b)).toBeCloseTo(0.8);
      expect(box.top(b)).toBeCloseTo(0.2);
      expect(box.bottom(b)).toBeCloseTo(0.8);
      expect(b.root).toEqual(location.TOP_LEFT);
    });

    it("should compose successive zooms onto the previous viewport", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.32);
      expect(box.right(b)).toBeCloseTo(0.68);
      expect(box.top(b)).toBeCloseTo(0.32);
      expect(box.bottom(b)).toBeCloseTo(0.68);
    });

    it("should follow the root of the current viewport", () => {
      const h = setup();
      act(() => h.ref.current?.reset());
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      const b = lastEvent(h.onChange).box;
      expect(b.root).toEqual(location.BOTTOM_LEFT);
      expect(box.top(b)).toBeCloseTo(0.8);
      expect(box.bottom(b)).toBeCloseTo(0.2);
    });

    it("should clear the mask once the zoom commits", () => {
      const h = setup();
      press(h.canvas, { x: 20, y: 20 });
      move(h.canvas, { x: 80, y: 80 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      release(h.canvas, { x: 80, y: 80 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should zoom the y axis for a short vertical drag", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 30 });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0);
      expect(box.right(b)).toBeCloseTo(1);
      expect(box.top(b)).toBeCloseTo(0.3);
      expect(box.bottom(b)).toBeCloseTo(0.5);
    });
  });

  describe("pan", () => {
    it("should translate the viewport opposite the drag", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 60, y: 50 }, { held: SHIFT });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(-0.4);
      expect(box.right(b)).toBeCloseTo(0.6);
      expect(box.top(b)).toBeCloseTo(-0.3);
      expect(box.bottom(b)).toBeCloseTo(0.7);
    });

    it("should never paint a mask", () => {
      const h = setup();
      press(h.canvas, { x: 20, y: 20 }, LEFT_BUTTON, SHIFT);
      move(h.canvas, { x: 80, y: 80 }, SHIFT);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, SHIFT);
    });

    it("should ignore cursor movement below the translation threshold", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      expect(h.onChange).toHaveBeenCalledTimes(1);
      move(h.canvas, { x: 51, y: 50 }, SHIFT);
      expect(h.onChange).toHaveBeenCalledTimes(1);
      move(h.canvas, { x: 60, y: 50 }, SHIFT);
      expect(h.onChange).toHaveBeenCalledTimes(2);
      expect(lastEvent(h.onChange).stage).toEqual("during");
    });

    it("should report a drag inside the click box as a click that keeps the view", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 54, y: 50 }, { held: SHIFT });
      expect(lastEvent(h.onChange).mode).toEqual("click");
      expect(box.left(readViewport(h))).toBeCloseTo(0);
    });

    it("should commit a pan that moved the view and ends in the click box", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      move(h.canvas, { x: 80, y: 50 }, SHIFT);
      move(h.canvas, { x: 54, y: 50 }, SHIFT);
      release(h.canvas, { x: 54, y: 50 }, LEFT_BUTTON, SHIFT);
      const { box: b, mode, stage } = lastEvent(h.onChange);
      expect(mode).toEqual("pan");
      expect(stage).toEqual("end");
      expect(box.left(b)).toBeCloseTo(-0.04);
      expect(box.left(readViewport(h))).toBeCloseTo(-0.04);
    });

    it("should commit a pan whose key releases before the button", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      move(h.canvas, { x: 80, y: 50 }, SHIFT);
      move(h.canvas, { x: 54, y: 50 }, SHIFT);
      release(h.canvas, { x: 54, y: 50 });
      const { box: b, mode, stage } = lastEvent(h.onChange);
      expect(mode).toEqual("pan");
      expect(stage).toEqual("end");
      expect(box.left(b)).toBeCloseTo(-0.04);
      expect(box.left(readViewport(h))).toBeCloseTo(-0.04);
    });

    it("should end a pan that comes back to its start with the view it started from", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      move(h.canvas, { x: 80, y: 50 }, SHIFT);
      move(h.canvas, { x: 51, y: 50 }, SHIFT);
      release(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      const { box: b, mode, stage } = lastEvent(h.onChange);
      expect(mode).toEqual("pan");
      expect(stage).toEqual("end");
      expect(box.left(b)).toBeCloseTo(0);
    });

    it("should keep the view on the cursor when a pan comes back to its start", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 }, LEFT_BUTTON, SHIFT);
      move(h.canvas, { x: 80, y: 50 }, SHIFT);
      move(h.canvas, { x: 51, y: 50 }, SHIFT);
      const { box: b, mode, stage } = lastEvent(h.onChange);
      expect(mode).toEqual("pan");
      expect(stage).toEqual("during");
      expect(box.left(b)).toBeCloseTo(-0.01);
    });

    it("should report a press that does not move the view as a click", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 51, y: 50 }, { held: SHIFT });
      expect(lastEvent(h.onChange).mode).toEqual("click");
    });

    it("should report a click at the point where the last pan stopped", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 50 }, { x: 50, y: 50 }, { held: SHIFT });
      drag(h.canvas, { x: 51, y: 50 }, { x: 52, y: 50 }, { held: SHIFT });
      expect(lastEvent(h.onChange).mode).toEqual("click");
    });
  });

  describe("select", () => {
    it("should emit the selected region without moving the viewport", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.2);
      expect(box.right(b)).toBeCloseTo(0.8);
      expect(readViewport(h)).toEqual(DEFAULT_VIEWPORT);
    });

    it("should leave the mask up after the selection commits", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
    });

    it("should clear the mask on cancel", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => h.result.current.cancel());
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
    });

    it("should span the full viewport height for a right click", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 50 }, RIGHT);
      const { box: b, mode } = lastEvent(h.onChange);
      expect(mode).toEqual("select");
      expect(box.left(b)).toBeCloseTo(0.5);
      expect(box.right(b)).toBeCloseTo(0.5);
      expect(box.top(b)).toBeCloseTo(0);
      expect(box.bottom(b)).toBeCloseTo(1);
    });

    it("should keep a right click that drifts vertically on the x axis", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 52 }, RIGHT);
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.5);
      expect(box.right(b)).toBeCloseTo(0.5);
      expect(box.top(b)).toBeCloseTo(0);
      expect(box.bottom(b)).toBeCloseTo(1);
    });

    it("should not commit a right drag that painted a mask", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, RIGHT);
      expect(h.onChange).not.toHaveBeenCalled();
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
    });
  });

  describe("click", () => {
    it("should report a sub-threshold left drag as a click", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 52, y: 52 });
      expect(h.onChange).toHaveBeenCalledTimes(1);
      const e = lastEvent(h.onChange);
      expect(e.mode).toEqual("click");
      expect(e.stage).toEqual("end");
      expect(e.cursor).toEqual({ x: 52, y: 52 });
      expect(e.box).toEqual(DEFAULT_VIEWPORT);
    });

    it("should not paint a mask for a sub-threshold drag", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 });
      move(h.canvas, { x: 52, y: 52 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      release(h.canvas, { x: 52, y: 52 });
    });

    it("should clear the mask when a zoom drag shrinks below the minimum span", () => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 });
      move(h.canvas, { x: 80, y: 50 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      move(h.canvas, { x: 55, y: 50 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      release(h.canvas, { x: 55, y: 50 });
      expect(lastEvent(h.onChange).mode).toEqual("click");
    });

    it.each([
      ["narrow", { x: 59, y: 50 }],
      ["short vertical", { x: 50, y: 58 }],
      ["short diagonal", { x: 58, y: 58 }],
      ["steep diagonal", { x: 57, y: 61 }],
    ])("should report a %s zoom drag as a click", (_, to) => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 });
      move(h.canvas, to);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      release(h.canvas, to);
      expect(h.onChange).toHaveBeenCalledTimes(1);
      const e = lastEvent(h.onChange);
      expect(e.mode).toEqual("click");
      expect(e.box).toEqual(DEFAULT_VIEWPORT);
    });

    it("should report a zoom drag off the canvas edge as a click", () => {
      const h = setup();
      press(h.canvas, { x: 96, y: 50 });
      move(h.canvas, { x: 120, y: 50 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      release(h.canvas, { x: 120, y: 50 });
      const e = lastEvent(h.onChange);
      expect(e.mode).toEqual("click");
      expect(e.box).toEqual(DEFAULT_VIEWPORT);
    });

    it("should zoom once a drag selects the minimum span", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 60, y: 50 });
      const { box: b, mode } = lastEvent(h.onChange);
      expect(mode).toEqual("zoom");
      expect(box.left(b)).toBeCloseTo(0.5);
      expect(box.right(b)).toBeCloseTo(0.6);
    });

    it("should clear the mask of a selection on a click", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, { x: 90, y: 90 }, { x: 90, y: 90 }, { held: ALT });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(h.result.current.cancelable).toBe(false);
      expect(lastEvent(h.onChange).mode).toEqual("click");
    });

    it("should clear the mask of a selection on a click in select mode", () => {
      const h = setup({ gestures: Viewport.SELECT_GESTURES });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      drag(h.canvas, { x: 50, y: 50 }, { x: 51, y: 51 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(lastEvent(h.onChange).mode).toEqual("click");
    });

    it("should keep the mask of a selection on a right click", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      const mask = h.result.current.maskBox;
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 50 }, RIGHT);
      expect(h.result.current.maskBox).toEqual(mask);
    });

    it("should not treat a pan smaller than the minimum zoom span as a click", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 57, y: 50 }, { held: SHIFT });
      const { box: b, mode } = lastEvent(h.onChange);
      expect(mode).toEqual("pan");
      expect(box.left(b)).toBeCloseTo(-0.07);
    });

    it("should not treat a select smaller than the minimum zoom span as a click", () => {
      const h = setup();
      drag(h.canvas, { x: 50, y: 50 }, { x: 57, y: 50 }, { held: ALT });
      const { box: b, mode } = lastEvent(h.onChange);
      expect(mode).toEqual("select");
      expect(box.left(b)).toBeCloseTo(0.5);
      expect(box.right(b)).toBeCloseTo(0.57);
    });
  });

  describe("context menu", () => {
    const openMenu = (canvas: HTMLElement, at: xy.XY) =>
      fireEvent.contextMenu(canvas, { button: 2, ...client(at) });
    const INSIDE = { x: 50, y: 50 };
    const OUTSIDE = { x: 90, y: 90 };

    it("should cancel the selection on a right click outside its mask", () => {
      const h = setup({ gestures: Viewport.SELECT_GESTURES });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      openMenu(h.canvas, OUTSIDE);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
    });

    it("should keep the selection on a right click inside its mask", () => {
      const h = setup({ gestures: Viewport.SELECT_GESTURES });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      const mask = h.result.current.maskBox;
      const calls = h.onChange.mock.calls.length;
      openMenu(h.canvas, INSIDE);
      expect(h.result.current.maskBox).toEqual(mask);
      expect(h.onChange.mock.calls).toHaveLength(calls);
    });

    it("should cancel a selection when the menu opens before the release", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      press(h.canvas, OUTSIDE, RIGHT.button);
      openMenu(h.canvas, OUTSIDE);
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
      release(h.canvas, OUTSIDE, RIGHT.button);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(box.areaIsZero(lastEvent(h.onChange).box)).toBe(true);
    });

    it("should run a right drag on when the menu opens on its press", () => {
      const h = setup();
      drag(h.canvas, { x: 10, y: 20 }, { x: 50, y: 80 }, { held: ALT });
      press(h.canvas, { x: 60, y: 20 }, RIGHT.button);
      openMenu(h.canvas, { x: 60, y: 20 });
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
      move(h.canvas, { x: 95, y: 80 });
      release(h.canvas, { x: 95, y: 80 }, RIGHT.button);
      const mask = h.result.current.maskBox;
      expect(box.left(mask)).toBeCloseTo(60);
      expect(box.right(mask)).toBeCloseTo(95);
    });

    it("should clear the selection on a right click in the frame around the canvas", () => {
      const frame = document.createElement("div");
      const h = setup({ frameRef: { current: frame } });
      document.body.appendChild(frame);
      onTestFinished(() => frame.remove());
      frame.appendChild(h.canvas);
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      openMenu(frame, { x: 50, y: 110 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
    });

    it.each([
      ["a context target", Menu.CONTEXT_TARGET],
      ["a part with its own menu", Menu.CONTEXT_MENU_CONTAINER],
    ])("should keep the selection on a right click on %s in the frame", (_, cls) => {
      const frame = document.createElement("div");
      const h = setup({ frameRef: { current: frame } });
      document.body.appendChild(frame);
      onTestFinished(() => frame.remove());
      const part = document.createElement("div");
      part.className = cls;
      const child = document.createElement("span");
      part.appendChild(child);
      frame.append(h.canvas, part);
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      const mask = h.result.current.maskBox;
      const calls = h.onChange.mock.calls.length;
      openMenu(child, OUTSIDE);
      expect(h.result.current.maskBox).toEqual(mask);
      expect(h.onChange.mock.calls).toHaveLength(calls);
    });

    it("should clear the selection when the menu belongs to an element around the frame", () => {
      const h = setup();
      const around = document.createElement("div");
      around.className = Menu.CONTEXT_MENU_CONTAINER;
      document.body.appendChild(around);
      onTestFinished(() => around.remove());
      around.appendChild(h.canvas);
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      openMenu(h.canvas, OUTSIDE);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should keep the selection on a right click outside the frame", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      openMenu(document.body, { x: 50, y: 110 });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
    });

    it("should cancel a selection when the menu opens after the release", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, OUTSIDE, OUTSIDE, RIGHT);
      openMenu(h.canvas, OUTSIDE);
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
    });

    it("should not emit a change on a right click with no selection", () => {
      const h = setup({ gestures: Viewport.SELECT_GESTURES });
      openMenu(h.canvas, OUTSIDE);
      expect(h.onChange).not.toHaveBeenCalled();
    });
  });

  describe("zoom reset", () => {
    it("should restore the decimal viewport", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 50 }, { held: CONTROL });
      expect(lastEvent(h.onChange).box).toEqual(box.DECIMAL);
      expect(readViewport(h)).toEqual(box.DECIMAL);
    });

    it("should reset through the imperative handle", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      act(() => h.ref.current?.reset());
      expect(lastEvent(h.onChange)).toEqual({
        box: box.DECIMAL,
        mode: "zoomReset",
        stage: "start",
        cursor: xy.ZERO,
      });
      expect(readViewport(h)).toEqual(box.DECIMAL);
    });
  });

  describe("bounded select", () => {
    const BOUND = { lower: 0.3, upper: 0.6 };
    // Bounds each select drag to BOUND, and resolves only when settle is called.
    const bounded = () => {
      const starts: number[] = [];
      let resolve = (): void => {};
      const selectBound = async (x: number): Promise<bounds.Bounds> => {
        starts.push(x);
        await new Promise<void>((r) => (resolve = r));
        return BOUND;
      };
      const h = setup({ selectBound });
      const settle = async () => {
        await act(async () => resolve());
      };
      return { h, starts, settle, selectBound };
    };

    it("should report the x where a select drag starts", () => {
      const { h, starts } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(starts).toHaveLength(1);
      expect(starts[0]).toBeCloseTo(0.4);
    });

    it("should commit a select drag only once its bound arrives", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(h.onChange).not.toHaveBeenCalled();
      await settle();
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.4);
      expect(box.right(b)).toBeCloseTo(0.6);
      expect(box.right(h.result.current.maskBox)).toBeCloseTo(60);
    });

    it("should end a select drag exactly at its bound", async () => {
      // Rounds up past the bound to six places.
      const upper = 0.6000006;
      const h = setup({ selectBound: async () => ({ lower: 0, upper }) });
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      await act(async () => {});
      expect(box.right(lastEvent(h.onChange).box)).toBe(upper);
    });

    it("should stop the mask at the bound during the drag", async () => {
      const { h, settle } = bounded();
      press(h.canvas, { x: 50, y: 20 }, LEFT_BUTTON, ALT);
      await settle();
      move(h.canvas, { x: 5, y: 80 }, ALT);
      expect(box.left(h.result.current.maskBox)).toBeCloseTo(30);
      expect(box.right(h.result.current.maskBox)).toBeCloseTo(50);
      release(h.canvas, { x: 5, y: 80 }, LEFT_BUTTON, ALT);
    });

    it("should commit each select drag with its own bound", async () => {
      const resolvers: Array<(b: bounds.Bounds) => void> = [];
      const h = setup({
        selectBound: async () => await new Promise((r) => resolvers.push(r)),
      });
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      press(h.canvas, { x: 10, y: 20 }, LEFT_BUTTON, ALT);
      await act(async () => resolvers[1]({ lower: 0, upper: 0.2 }));
      await act(async () => resolvers[0](BOUND));
      expect(box.right(lastEvent(h.onChange).box)).toBeCloseTo(0.6);
      move(h.canvas, { x: 80, y: 80 }, ALT);
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, ALT);
      await act(async () => {});
      expect(box.right(lastEvent(h.onChange).box)).toBeCloseTo(0.2);
    });

    it("should bound a drag that ends as a select from where it started", async () => {
      const { h, starts, settle } = bounded();
      press(h.canvas, { x: 40, y: 20 });
      move(h.canvas, { x: 50, y: 40 });
      move(h.canvas, { x: 80, y: 80 }, ALT);
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, ALT);
      expect(starts).toHaveLength(1);
      expect(starts[0]).toBeCloseTo(0.4);
      await settle();
      const b = lastEvent(h.onChange).box;
      expect(lastEvent(h.onChange).mode).toEqual("select");
      expect(box.right(b)).toBeCloseTo(0.6);
    });

    it("should not keep the bound of a select drag that a cancel ended", () => {
      const { h, starts } = bounded();
      press(h.canvas, { x: 40, y: 20 }, LEFT_BUTTON, ALT);
      act(() => h.result.current.cancel());
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, ALT);
      drag(h.canvas, { x: 10, y: 20 }, { x: 30, y: 80 }, { held: ALT });
      expect(starts).toHaveLength(2);
      expect(starts[1]).toBeCloseTo(0.1);
    });

    it("should not commit a select drag that a cancel ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => h.result.current.cancel());
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("cancel");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a reset ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => h.ref.current?.reset());
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("zoomReset");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a zoom reset gesture ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, { x: 10, y: 20 }, { x: 30, y: 80 }, { held: CONTROL });
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("zoomReset");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a wheel zoom ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => {
        fireEvent.wheel(h.canvas, { deltaY: -100, ...client({ x: 50, y: 50 }) });
      });
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("zoom");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a zoom drag ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, { x: 10, y: 10 }, { x: 30, y: 30 });
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("zoom");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a pan ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, { x: 50, y: 50 }, { x: 70, y: 50 }, { held: SHIFT });
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("pan");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a click ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      drag(h.canvas, { x: 50, y: 50 }, { x: 50, y: 50 });
      await settle();
      expect(lastEvent(h.onChange).mode).toEqual("click");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a sync ended before its bound", async () => {
      const { h, settle } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => h.ref.current?.sync(box.DECIMAL));
      await settle();
      expect(h.onChange).not.toHaveBeenCalled();
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not commit a select drag that a new initial view ended before its bound", async () => {
      const { h, settle, selectBound } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      h.rerender({ selectBound, initial: box.DECIMAL });
      await settle();
      expect(h.onChange).not.toHaveBeenCalled();
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should not keep the bound of a select drag that a zoom reset ended", () => {
      const { h, starts } = bounded();
      press(h.canvas, { x: 40, y: 20 }, LEFT_BUTTON, ALT);
      move(h.canvas, { x: 60, y: 60 }, ALT);
      release(h.canvas, { x: 80, y: 80 }, LEFT_BUTTON, CONTROL);
      drag(h.canvas, { x: 10, y: 20 }, { x: 30, y: 80 }, { held: ALT });
      expect(starts).toHaveLength(2);
      expect(starts[1]).toBeCloseTo(0.1);
    });

    it("should not bound a zoom", () => {
      const { h, starts } = bounded();
      drag(h.canvas, { x: 40, y: 20 }, { x: 80, y: 80 });
      expect(starts).toHaveLength(0);
      expect(box.right(lastEvent(h.onChange).box)).toBeCloseTo(0.8);
    });
  });

  describe("wheel", () => {
    it("should clear the mask", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      act(() => {
        fireEvent.wheel(h.canvas, { deltaY: -100, ...client({ x: 50, y: 50 }) });
      });
      expect(lastEvent(h.onChange).mode).toEqual("zoom");
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });
  });

  describe("cancelable", () => {
    it("should be false with no drag and no mask", () => {
      const h = setup();
      expect(h.result.current.cancelable).toBe(false);
    });

    it("should be true while a drag is in progress", () => {
      const h = setup({ gestures: Viewport.PAN_GESTURES });
      press(h.canvas, { x: 20, y: 20 });
      move(h.canvas, { x: 80, y: 80 });
      expect(h.result.current.cancelable).toBe(true);
      release(h.canvas, { x: 80, y: 80 });
      expect(h.result.current.cancelable).toBe(false);
    });

    it("should stay true while a select mask shows, until a cancel", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(h.result.current.cancelable).toBe(true);
      act(() => h.result.current.cancel());
      expect(h.result.current.cancelable).toBe(false);
    });
  });

  describe("sync", () => {
    const VIEW = box.construct(0.2, 0, 0.4, 1, location.TOP_LEFT);

    it("should move the view without emitting a change", () => {
      const h = setup();
      act(() => h.ref.current?.sync(VIEW));
      expect(h.onChange).not.toHaveBeenCalled();
      expect(readViewport(h)).toEqual(VIEW);
    });

    it("should mask a selection at its place in the synced view", () => {
      const h = setup();
      const selection = box.construct(0.3, 0, 0.1, 1, location.TOP_LEFT);
      act(() => h.ref.current?.sync(VIEW, selection));
      const m = h.result.current.maskBox;
      expect(box.left(m)).toBeCloseTo(25);
      expect(box.width(m)).toBeCloseTo(25);
      expect(box.height(m)).toBeCloseTo(100);
    });

    it("should clear the mask for a sync with no selection", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      act(() => h.ref.current?.sync(VIEW));
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should report whether a mask shows", () => {
      const h = setup();
      expect(h.ref.current?.masked()).toBe(false);
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(h.ref.current?.masked()).toBe(true);
      press(h.canvas, { x: 50, y: 50 });
      release(h.canvas, { x: 50, y: 50 });
      expect(h.ref.current?.masked()).toBe(false);
    });

    it("should start the next zoom from the synced view", () => {
      const h = setup();
      act(() => h.ref.current?.sync(VIEW));
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.28);
      expect(box.right(b)).toBeCloseTo(0.52);
    });
  });

  describe("mask", () => {
    const OFFSET = box.construct(50, 100, 200, 400);

    it("should be relative to the canvas origin", () => {
      const h = setup({}, OFFSET);
      press(h.canvas, { x: 100, y: 200 });
      move(h.canvas, { x: 150, y: 300 });
      const m = h.result.current.maskBox;
      expect(box.left(m)).toEqual(50);
      expect(box.top(m)).toEqual(100);
      expect(box.width(m)).toEqual(50);
      expect(box.height(m)).toEqual(100);
    });

    it("should clamp to the canvas", () => {
      const h = setup({}, OFFSET);
      press(h.canvas, { x: 100, y: 200 });
      move(h.canvas, { x: 400, y: 900 });
      const m = h.result.current.maskBox;
      expect(box.right(m)).toEqual(200);
      expect(box.bottom(m)).toEqual(400);
    });

    it("should snap a short drag to the full canvas height", () => {
      const h = setup();
      press(h.canvas, { x: 20, y: 40 });
      move(h.canvas, { x: 80, y: 60 });
      const m = h.result.current.maskBox;
      expect(box.top(m)).toEqual(0);
      expect(box.bottom(m)).toEqual(100);
      expect(box.left(m)).toEqual(20);
      expect(box.right(m)).toEqual(80);
    });

    it("should snap a narrow drag to the full canvas width", () => {
      const h = setup();
      press(h.canvas, { x: 40, y: 20 });
      move(h.canvas, { x: 60, y: 80 });
      const m = h.result.current.maskBox;
      expect(box.left(m)).toEqual(0);
      expect(box.right(m)).toEqual(100);
      expect(box.top(m)).toEqual(20);
      expect(box.bottom(m)).toEqual(80);
    });

    it("should not snap when the threshold is zero", () => {
      const h = setup({ threshold: { width: 0, height: 0 } });
      press(h.canvas, { x: 20, y: 40 });
      move(h.canvas, { x: 80, y: 60 });
      const m = h.result.current.maskBox;
      expect(box.top(m)).toEqual(40);
      expect(box.bottom(m)).toEqual(60);
    });

    it.each([
      ["up", { x: 50, y: 30 }, 30, 50],
      ["down", { x: 50, y: 70 }, 50, 70],
      ["up with drift", { x: 53, y: 30 }, 30, 50],
    ])("should snap a short drag %s to the full canvas width", (_, to, top, bottom) => {
      const h = setup();
      press(h.canvas, { x: 50, y: 50 });
      move(h.canvas, to);
      const m = h.result.current.maskBox;
      expect(box.left(m)).toEqual(0);
      expect(box.right(m)).toEqual(100);
      expect(box.top(m)).toEqual(top);
      expect(box.bottom(m)).toEqual(bottom);
    });

    it("should snap a short diagonal drag to the full canvas height", () => {
      const h = setup();
      press(h.canvas, { x: 30, y: 30 });
      move(h.canvas, { x: 50, y: 55 });
      const m = h.result.current.maskBox;
      expect(box.top(m)).toEqual(0);
      expect(box.bottom(m)).toEqual(100);
      expect(box.left(m)).toEqual(30);
      expect(box.right(m)).toEqual(50);
    });

    it("should snap a drag off the canvas by the part inside the canvas", () => {
      const h = setup();
      press(h.canvas, { x: 96, y: 50 });
      move(h.canvas, { x: 140, y: 100 });
      const m = h.result.current.maskBox;
      expect(box.left(m)).toEqual(0);
      expect(box.right(m)).toEqual(100);
      expect(box.top(m)).toEqual(50);
      expect(box.bottom(m)).toEqual(100);
    });
  });

  describe("wheel zoom", () => {
    // The wheel handler listens on the window, so a measure per event would force a
    // layout read per mounted viewport.
    it("should not measure the canvas for wheel events outside it", () => {
      const h = setup();
      const outside = document.createElement("div");
      document.body.appendChild(outside);
      canvases.push(outside);
      h.measure.mockClear();
      fireEvent.wheel(outside, { deltaY: 1 });
      expect(h.measure).not.toHaveBeenCalled();
      fireEvent.wheel(h.canvas, { deltaY: 1 });
      expect(h.measure).toHaveBeenCalled();
    });

    it("should ignore wheel events outside the canvas bounds", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 500, clientY: 500 });
      expect(h.onChange).not.toHaveBeenCalled();
    });

    it("should zoom out around the cursor on a downward wheel", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50 });
      const e = lastEvent(h.onChange);
      expect(e.mode).toEqual("zoom");
      expect(e.stage).toEqual("end");
      expect(e.cursor).toEqual({ x: 50, y: 50 });
      expect(box.left(e.box)).toBeCloseTo(-0.0175);
      expect(box.right(e.box)).toBeCloseTo(1.0175);
      expect(box.top(e.box)).toBeCloseTo(-0.0175);
      expect(box.bottom(e.box)).toBeCloseTo(1.0175);
    });

    it("should zoom in around the cursor on an upward wheel", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: -1, clientX: 50, clientY: 50 });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0.0175);
      expect(box.right(b)).toBeCloseTo(0.9825);
    });

    it("should anchor the zoom on an off-center cursor", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 0, clientY: 0 });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toBeCloseTo(0);
      expect(box.right(b)).toBeCloseTo(1.035);
    });

    it("should hold the x axis fixed while Control is held", () => {
      const h = setup();
      fireEvent.keyDown(document.body, { key: "Control", ...CONTROL });
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50 });
      fireEvent.keyUp(document.body, { key: "Control" });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toEqual(0);
      expect(box.right(b)).toEqual(1);
      expect(box.bottom(b)).toBeCloseTo(1.0175);
    });

    it("should hold the y axis fixed while Alt is held", () => {
      const h = setup();
      fireEvent.keyDown(document.body, { key: "Alt", ...ALT });
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50 });
      fireEvent.keyUp(document.body, { key: "Alt" });
      const b = lastEvent(h.onChange).box;
      expect(box.top(b)).toEqual(0);
      expect(box.bottom(b)).toEqual(1);
      expect(box.right(b)).toBeCloseTo(1.0175);
    });

    it("should zoom both axes for a pinch, whose wheel event carries Control", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50, ...CONTROL });
      const b = lastEvent(h.onChange).box;
      expect(box.right(b)).toBeCloseTo(1.0175);
      expect(box.bottom(b)).toBeCloseTo(1.0175);
    });

    it("should not zoom for a horizontal scroll", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaX: 1, deltaY: 0, clientX: 50, clientY: 50 });
      expect(h.onChange).not.toHaveBeenCalled();
    });

    it("should not zoom for a mostly horizontal scroll", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaX: 40, deltaY: 1, clientX: 50, clientY: 50 });
      expect(h.onChange).not.toHaveBeenCalled();
    });

    it("should accumulate onto the current viewport", () => {
      const h = setup();
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50 });
      fireEvent.wheel(h.canvas, { deltaY: 1, clientX: 50, clientY: 50 });
      expect(box.width(lastEvent(h.onChange).box)).toBeCloseTo(1.035 * 1.035);
    });
  });

  describe("mode preview", () => {
    it("should report the default mode at rest", () => {
      expect(setup().result.current.mode).toEqual("zoom");
      expect(setup({ gestures: Viewport.PAN_GESTURES }).result.current.mode).toEqual(
        "pan",
      );
    });

    it.each([
      ["Shift", SHIFT, "pan"],
      ["Alt", ALT, "select"],
      ["Control", CONTROL, "zoomReset"],
    ])("should preview %s as %s while held", (key, held, mode) => {
      const h = setup();
      move(h.canvas, { x: 50, y: 50 });
      fireEvent.keyDown(document.body, { key, ...held });
      expect(h.result.current.mode).toEqual(mode);
      fireEvent.keyUp(document.body, { key });
      expect(h.result.current.mode).toEqual("zoom");
    });

    it("should not preview a mode while the cursor is outside the canvas", () => {
      const h = setup();
      fireEvent.pointerMove(document.body, pointer({ x: 500, y: 500 }, NO_BUTTON, {}));
      fireEvent.keyDown(document.body, { key: "Shift", ...SHIFT });
      expect(h.result.current.mode).toEqual("zoom");
    });
  });

  describe("initial viewport", () => {
    const INITIAL = box.construct(
      { x: 0.25, y: 0.25 },
      { x: 0.75, y: 0.75 },
      undefined,
      undefined,
      location.BOTTOM_LEFT,
    );

    it("should start from the initial box", () => {
      expect(readViewport(setup({ initial: INITIAL }))).toEqual(INITIAL);
    });

    it("should re-seed the viewport when the initial box changes", () => {
      const h = setup();
      expect(readViewport(h)).toEqual(DEFAULT_VIEWPORT);
      h.rerender({ initial: INITIAL });
      expect(readViewport(h)).toEqual(INITIAL);
    });

    it("should clear the mask when the initial box changes", () => {
      const h = setup();
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      h.rerender({ initial: INITIAL });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should clear the mask when a new initial box holds the same view", () => {
      const h = setup({ initial: INITIAL });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
      h.rerender({ initial: box.copy(INITIAL) });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
    });

    it("should keep the mask when a render keeps the initial box", () => {
      const h = setup({ initial: INITIAL });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      h.rerender({ initial: INITIAL });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(false);
    });

    it("should clear the mask when the same initial box moves the view back", () => {
      const h = setup({ initial: INITIAL });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 });
      drag(h.canvas, { x: 20, y: 20 }, { x: 80, y: 80 }, { held: ALT });
      h.rerender({ initial: box.copy(INITIAL) });
      expect(box.areaIsZero(h.result.current.maskBox)).toBe(true);
      expect(readViewport(h)).toEqual(INITIAL);
    });
  });

  describe("truncation", () => {
    it("should truncate a normal viewport to six places", () => {
      const h = setup({}, box.construct(0, 0, 300, 300));
      drag(h.canvas, { x: 10, y: 10 }, { x: 110, y: 10 }, { held: SHIFT });
      const b = lastEvent(h.onChange).box;
      expect(box.left(b)).toEqual(-0.333333);
      expect(box.right(b)).toEqual(0.666667);
    });

    it("should retain precision for a viewport smaller than a thousandth", () => {
      const initial = box.construct(
        { x: 0, y: 0 },
        { x: 1e-5, y: 1e-5 },
        undefined,
        undefined,
        location.BOTTOM_LEFT,
      );
      const h = setup({ initial });
      drag(h.canvas, { x: 50, y: 50 }, { x: 83, y: 50 }, { held: SHIFT });
      expect(box.left(lastEvent(h.onChange).box)).toBeCloseTo(-3.3e-6, 9);
    });
  });

  it("should not emit before the canvas element is attached", () => {
    const onChange = vi.fn<Viewport.UseHandler>();
    const detached = document.createElement("div");
    detached.getBoundingClientRect = mockBoundingClientRect(0, 0, 100, 100);
    document.body.appendChild(detached);
    canvases.push(detached);
    renderHook(() => Viewport.use({ onChange }), { wrapper: Wrapper });
    drag(detached, { x: 20, y: 20 }, { x: 80, y: 80 });
    expect(onChange).not.toHaveBeenCalled();
  });
});

// Each gesture as its name and its bindings, such as "Pan: Shift+Drag, Middle drag".
const print = (gestures: Viewport.GestureDescription[]): string[] =>
  gestures.map(
    ({ name, bindings }) => `${name}: ${bindings.map(Shortcut.format).join(", ")}`,
  );

describe("Viewport.describeGestures", () => {
  it("should zoom to an area on a drag in zoom mode", () => {
    expect(print(Viewport.describeGestures(Viewport.DEFAULT_GESTURES.zoom))).toEqual([
      "Zoom to an area: Drag",
      "Pan: Shift+Drag, Middle drag",
      "Select a span: Alt+Drag, Right drag",
      "Reset the zoom: Mod+Click",
      "Zoom: Scroll",
      "Zoom along X: Alt+Scroll",
      "Zoom along Y: Mod+Scroll",
    ]);
  });

  it("should select a span on a drag in select mode", () => {
    expect(
      print(Viewport.describeGestures(Viewport.DEFAULT_GESTURES.select)).slice(0, 3),
    ).toEqual([
      "Zoom to an area: Alt+Drag",
      "Pan: Shift+Drag, Middle drag",
      "Select a span: Drag",
    ]);
  });
});
