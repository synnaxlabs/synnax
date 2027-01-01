// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { useCombinedStateAndRef, useStateRef } from "@synnaxlabs/lyra/hooks";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { findParent } from "@synnaxlabs/lyra/util";
import { bounds, box, type dimensions, location, scale, xy } from "@synnaxlabs/x";
import {
  type ForwardedRef,
  type RefObject,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import * as z from "zod";

export interface UseEvent {
  box: box.Box;
  cursor: xy.XY;
  mode: Mode;
  stage: Stage;
}

/** The part of a gesture an event reports: its press, a move, or its release. */
export type Stage = "start" | "during" | "end";

export type UseHandler = (e: UseEvent) => void;

/** A mouse button, as `PointerEvent.button` numbers them. */
export type MouseButton = "left" | "middle" | "right";

const MOUSE_BUTTONS: MouseButton[] = ["left", "middle", "right"];
const LEFT_BUTTON = 0;
const RIGHT_BUTTON = 2;

/**
 * A key held with a mouse button. Mod shows as Command on macOS and Control elsewhere,
 * but either key holds it on every platform.
 */
export type Modifier = "Shift" | "Alt" | "Mod";

/** A press of a mouse button, alone or with one modifier key. */
export interface Gesture {
  button: MouseButton;
  modifier?: Modifier;
}

const GESTURE_MODES = ["zoom", "pan", "select", "zoomReset"] as const;
type GestureMode = (typeof GESTURE_MODES)[number];

/** The gestures that start each mode. */
export type Gestures = Record<GestureMode, Gesture[]>;

export interface UseRefValue {
  reset: () => void;
  /**
   * Moves the view to view without emitting a change. Masks selection, a box in the
   * space of view, or clears the mask when selection is zero.
   */
  sync: (view: box.Box, selection?: box.Box) => void;
  /** Returns whether the viewport shows a mask now. */
  masked: () => boolean;
}

export interface UseProps {
  gestures?: Gestures;
  onChange?: UseHandler;
  resetOnDoubleClick?: boolean;
  threshold?: dimensions.Dimensions;
  /**
   * The home view. Each new box, even one equal to the last, resets the view and clears
   * the mask.
   */
  initial?: box.Box;
  ref?: RefObject<UseRefValue | undefined> | ForwardedRef<UseRefValue | undefined>;
  /**
   * Called as a select drag starts, with the x of the press in the decimal space of the
   * view. Resolves to the x bounds, in the same space, that the drag stays inside. The
   * drag commits once it resolves. It must not reject: it handles its own errors.
   */
  selectBound?: (x: number) => Promise<bounds.Bounds>;
  /**
   * The element around the canvas that opens the same context menu. A right click in it
   * but outside the mask clears the selection, except on a part that has its own menu.
   * Defaults to the canvas.
   */
  frameRef?: RefObject<HTMLElement | null>;
}

export interface UseReturn {
  /** The mode a left drag would start now, for the cursor. */
  mode: Mode;
  maskBox: box.Box;
  ref: React.RefObject<HTMLDivElement | null>;
  /** Ends the drag in progress and clears the mask, without a change to the view. */
  cancel: () => void;
  /** Whether a drag is in progress or a mask is shown, so a cancel does something. */
  cancelable: boolean;
}

// Tiered truncation of the viewport box simplifies log diffs, cuts re-renders, and
// prevents floating point errors.
const HIGH_TRUNC_PRECISION = 11;
const LOW_TRUNC_PRECISION = 6;
// The cursor moves this far before a pan updates the viewport. A larger value cuts
// re-renders but makes the pan less smooth.
const CURSOR_TRANSLATION_THRESHOLD = 2; // px
// The threshold at which an action is considered a click, and not a drag.
const CLICK_THRESHOLD = 5; // px
// The smallest span a zoom can select. A smaller zoom counts as a click.
const MIN_ZOOM_SPAN = 10; // px

const isClick = (b: box.Box): boolean =>
  box.width(b) < CLICK_THRESHOLD && box.height(b) < CLICK_THRESHOLD;

const isSmallZoom = (selection: box.Box): boolean =>
  Math.min(box.width(selection), box.height(selection)) < MIN_ZOOM_SPAN;

const calculateTruncPrecision = (b: box.Box): number => {
  const width: number = box.width(b);
  const height: number = box.height(b);
  const minDim: number = Math.min(width, height);
  if (minDim < 0.001) return HIGH_TRUNC_PRECISION;
  return LOW_TRUNC_PRECISION;
};

export const MODES = ["zoom", "pan", "select", "zoomReset", "cancel", "click"] as const;
export const modeZ = z.enum(MODES);
export type Mode = (typeof MODES)[number];
export const MASK_MODES: Mode[] = ["zoom", "select"];

const LEFT: Gesture = { button: "left" };
const MIDDLE: Gesture = { button: "middle" };
const RIGHT: Gesture = { button: "right" };
const LEFT_SHIFT: Gesture = { button: "left", modifier: "Shift" };
const LEFT_ALT: Gesture = { button: "left", modifier: "Alt" };
const LEFT_MOD: Gesture = { button: "left", modifier: "Mod" };

export const ZOOM_GESTURES: Gestures = {
  zoom: [LEFT],
  pan: [LEFT_SHIFT, MIDDLE],
  select: [LEFT_ALT, RIGHT],
  zoomReset: [LEFT_MOD],
};

export const PAN_GESTURES: Gestures = {
  pan: [LEFT, MIDDLE],
  zoom: [LEFT_SHIFT],
  select: [LEFT_ALT],
  zoomReset: [LEFT_MOD],
};

export const SELECT_GESTURES: Gestures = {
  select: [LEFT],
  pan: [LEFT_SHIFT, MIDDLE],
  zoom: [LEFT_ALT],
  zoomReset: [LEFT_MOD],
};

export const DEFAULT_GESTURES: Record<Mode, Gestures> = {
  zoom: ZOOM_GESTURES,
  pan: PAN_GESTURES,
  select: SELECT_GESTURES,
  zoomReset: ZOOM_GESTURES,
  click: ZOOM_GESTURES,
  cancel: ZOOM_GESTURES,
};

const NO_MODIFIERS: Cursor.Modifiers = {
  shiftKey: false,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
};

const holds = (modifier: Modifier, e: Cursor.Modifiers): boolean => {
  if (modifier === "Shift") return e.shiftKey;
  if (modifier === "Alt") return e.altKey;
  return e.ctrlKey || e.metaKey;
};

/**
 * @returns the mode that a press of a button, numbered as `PointerEvent.button` numbers
 * it, starts with the modifiers of e, or null when no gesture uses the button. A
 * gesture whose modifier e holds wins over a plain one.
 */
export const modeOf = (
  gestures: Gestures,
  button: number,
  e: Cursor.Modifiers,
): GestureMode | null => {
  const name = MOUSE_BUTTONS[button];
  let plain: GestureMode | null = null;
  for (const mode of GESTURE_MODES)
    for (const gesture of gestures[mode]) {
      if (gesture.button !== name) continue;
      if (gesture.modifier != null) {
        if (holds(gesture.modifier, e)) return mode;
      } else if (plain == null) plain = mode;
    }
  return plain;
};

const CLICKS: Record<MouseButton, string> = {
  left: "Click",
  middle: "Middle click",
  right: "Right click",
};

const DRAGS: Record<MouseButton, string> = {
  left: "Drag",
  middle: "Middle drag",
  right: "Right drag",
};

const chordOf = (key: string, modifier?: Modifier): Shortcut.Binding => [
  {
    key,
    mod: modifier === "Mod",
    alt: modifier === "Alt",
    shift: modifier === "Shift",
    control: false,
  },
];

/** @returns a click of the gesture as a binding, for {@link Shortcut.Text} to print. */
export const bindingOf = ({ button, modifier }: Gesture): Shortcut.Binding =>
  chordOf(CLICKS[button], modifier);

/** @returns a drag of the gesture as a binding, for {@link Shortcut.Text} to print. */
export const dragBindingOf = ({ button, modifier }: Gesture): Shortcut.Binding =>
  chordOf(DRAGS[button], modifier);

/**
 * @returns a scroll with the modifier as a binding, for {@link Shortcut.Text} to print.
 */
export const scrollBindingOf = (modifier?: Modifier): Shortcut.Binding =>
  chordOf("Scroll", modifier);

/** A gesture as a person reads it, such as "Pan" on Shift+Drag. */
export interface GestureDescription {
  /** Unique among the gestures of one view. */
  key: string;
  name: string;
  bindings: Shortcut.Binding[];
}

// A scroll with each of these keys held zooms along one axis only.
const ZOOM_X_MODIFIER: Modifier = "Alt";
const ZOOM_Y_MODIFIER: Modifier = "Mod";

/**
 * @returns the mouse gestures of a viewport with the gestures, as a person reads them.
 */
export const describeGestures = ({
  zoom,
  pan,
  select,
  zoomReset,
}: Gestures): GestureDescription[] => [
  { key: "zoom-area", name: "Zoom to an area", bindings: zoom.map(dragBindingOf) },
  { key: "pan", name: "Pan", bindings: pan.map(dragBindingOf) },
  { key: "select", name: "Select a span", bindings: select.map(dragBindingOf) },
  { key: "reset", name: "Reset the zoom", bindings: zoomReset.map(bindingOf) },
  { key: "zoom", name: "Zoom", bindings: [scrollBindingOf()] },
  {
    key: "zoom-x",
    name: "Zoom along X",
    bindings: [scrollBindingOf(ZOOM_X_MODIFIER)],
  },
  {
    key: "zoom-y",
    name: "Zoom along Y",
    bindings: [scrollBindingOf(ZOOM_Y_MODIFIER)],
  },
];

/** @returns the PointerEvent.button numbers that start a gesture. */
const buttonsOf = (gestures: Gestures): number[] =>
  MOUSE_BUTTONS.flatMap((button, i) =>
    GESTURE_MODES.some((mode) => gestures[mode].some((g) => g.button === button))
      ? [i]
      : [],
  );

// Matches the elements that have a context menu of their own.
const MENU_OWNERS = `.${Menu.CONTEXT_TARGET}, .${Menu.CONTEXT_MENU_CONTAINER}`;

const D = box.construct(0, 0, 1, 1, location.TOP_LEFT);

const DEFAULT_THRESHOLD = { width: 30, height: 50 };

interface DragEvent {
  stage: Stage;
  box: box.Box;
  cursor: xy.XY;
  /** The button of the press, as `PointerEvent.button` numbers it. */
  button: number;
  modifiers: Cursor.Modifiers;
}

export const use = ({
  onChange,
  gestures = ZOOM_GESTURES,
  initial = D,
  threshold = DEFAULT_THRESHOLD,
  ref,
  selectBound,
  frameRef,
}: UseProps): UseReturn => {
  const defaultMode = modeOf(gestures, LEFT_BUTTON, NO_MODIFIERS) ?? "zoom";
  const modifiers = Cursor.useModifiersRef();
  const [maskBox, setMaskBox, maskBoxRef] = useCombinedStateAndRef<box.Box>(box.ZERO);
  // The button of the drag in progress, or null when none is.
  const [dragButton, setDragButton, dragButtonRef] = useCombinedStateAndRef<
    number | null
  >(null);
  // The bound of the select drag in progress, or null when none is.
  const dragBoundRef = useRef<DragBound | null>(null);
  // Counts the cancels, the clicks, and the view changes, so a select drag that waits
  // for its bound drops when one comes after its release.
  const generationRef = useRef(0);
  const [previewMode, setPreviewMode] = useState<Mode>(defaultMode);
  const [stateRef, setStateRef] = useStateRef<box.Box>(initial);
  // The cursor of the last pan change. Each change re-renders, so a pan sends one only
  // once the cursor moves CURSOR_TRANSLATION_THRESHOLD or more from this point.
  const prevCursorRef = useRef<xy.XY>(xy.ZERO);
  // Whether the drag in progress sent a pan change, so its release is no click.
  const pannedRef = useRef(false);
  const canvasRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    generationRef.current++;
    setMaskBox(box.ZERO);
    setStateRef(() => box.truncate(initial, calculateTruncPrecision(initial)));
  }, [initial]);
  useEffect(() => setPreviewMode(defaultMode), [defaultMode]);

  const handleZoomSelect = (
    selection: box.Box,
    prev: box.Box,
    canvas: box.Box,
  ): box.Box => {
    const next = constructScale(prev, canvas).box(selection);
    return box.truncate(next, calculateTruncPrecision(next));
  };

  // selectionOf returns the box of a drag clipped to the canvas, grown to full size
  // where it is thin, and held inside the x bound.
  const selectionOf = (b: box.Box, canvas: box.Box, bound: bounds.Bounds): box.Box =>
    clampX(
      fullSize(threshold, box.intersection(b, canvas), canvas),
      constructScale(stateRef.current, canvas).reverse(),
      bound,
    );

  // endDrag commits a drag that ended, with its selection held inside bound.
  const endDrag = (
    { box: box_, button, cursor, mode, canvas }: EndedDrag,
    bound: bounds.Bounds,
  ): void => {
    const stage = "end";
    const selection = selectionOf(box_, canvas, bound);
    const isClick_ = isClick(box_) || (mode === "zoom" && isSmallZoom(selection));
    // A drag that moved the view commits as a pan, even when a key released before the
    // button makes its release a click.
    const panned = pannedRef.current && (mode === "pan" || isClick_);
    if (isClick_ && mode === "zoom") setMaskBox(box.ZERO);
    const isContext = button === RIGHT_BUTTON;
    // This prevents clicks from being registered as a drag
    if (isClick_ && !isContext && !panned) {
      generationRef.current++;
      setMaskBox(box.ZERO);
      onChange?.({ box: stateRef.current, mode: "click", stage, cursor });
      return;
    }
    setStateRef((prev) => {
      if (panned || mode === "pan") {
        const next = handlePan(box_, prev, canvas);
        if (!panned && box.equals(next, prev)) return prev;
        generationRef.current++;
        onChange?.({ box: next, mode: "pan", stage, cursor });
        return next;
      }
      // The bound holds the exact edges of the selection, which the rounding of the
      // selection could move.
      const next = clampX(
        handleZoomSelect(selection, prev, canvas),
        scale.XY.IDENTITY,
        bound,
      );
      if (isContext && !box.areaIsZero(maskBoxRef.current)) return prev;
      onChange?.({ box: next, mode, stage, cursor });

      if (mode === "zoom") {
        generationRef.current++;
        setMaskBox(box.ZERO);
        return next;
      }
      if (!isClick_) setMaskBox(toMask(selection, canvas));
      return box.truncate(prev, calculateTruncPrecision(prev));
    });
  };

  // The mode of each event comes from the button of the press and the modifiers of the
  // event, so a key pressed or released during a drag changes its mode.
  const handleDrag = ({
    stage,
    box: box_,
    cursor,
    button,
    modifiers: held,
  }: DragEvent): void => {
    if (canvasRef.current == null) return;
    const mode = modeOf(gestures, button, held);
    const canvas = box.construct(canvasRef.current);
    if (stage === "start") {
      pannedRef.current = false;
      prevCursorRef.current = cursor;
    }
    // A drag can end in any mode. A select end clears its bound once it reads it.
    if (stage === "end" && mode !== "select") dragBoundRef.current = null;
    if (mode == null) return;

    if (mode === "zoomReset") {
      generationRef.current++;
      setMaskBox(box.ZERO);
      onChange?.({ box: box.DECIMAL, mode, stage, cursor });
      return setStateRef(box.DECIMAL);
    }

    // A drag that starts as another mode can end as a select, so the bound loads at the
    // first select event, from where the drag started.
    if (mode === "select" && dragBoundRef.current == null && selectBound != null) {
      const x = constructScale(stateRef.current, canvas).x.pos(box_.one.x);
      const drag: DragBound = { bound: null, loaded: selectBound(x) };
      void drag.loaded.then((b) => (drag.bound = b));
      dragBoundRef.current = drag;
    }
    if (stage === "end") {
      const drag = dragBoundRef.current;
      dragBoundRef.current = null;
      const args = { box: box_, button, cursor, mode, canvas };
      // A select drag that ends before its bound arrives commits once it does.
      if (drag != null && drag.bound == null) {
        const generation = generationRef.current;
        void drag.loaded.then((b) => {
          if (generationRef.current === generation) endDrag(args, b);
        });
      } else endDrag(args, drag?.bound ?? bounds.INFINITE);
      return;
    }
    const bound =
      mode === "select"
        ? (dragBoundRef.current?.bound ?? bounds.INFINITE)
        : bounds.INFINITE;
    const selection = selectionOf(box_, canvas, bound);
    const isClick_ = isClick(box_) || (mode === "zoom" && isSmallZoom(selection));
    if (isClick_ && mode === "zoom") setMaskBox(box.ZERO);

    if (MASK_MODES.includes(mode)) {
      if (isClick_) return;
      return setMaskBox(toMask(selection, canvas));
    }

    setMaskBox((prev) => (!box.areaIsZero(prev) ? box.ZERO : prev));
    // A pan starts to move the view only once the drag leaves the click box, so a
    // click never moves it.
    if (
      stage === "during" &&
      ((!pannedRef.current && isClick(box_)) ||
        xy.distance(cursor, prevCursorRef.current) < CURSOR_TRANSLATION_THRESHOLD)
    )
      return;
    prevCursorRef.current = cursor;
    if (stage === "during") pannedRef.current = true;
    const next = handlePan(box_, stateRef.current, canvas);
    onChange?.({ box: next, mode, stage, cursor });
  };

  // clearSelection leaves a drag in progress running.
  const clearSelection = (): void => {
    generationRef.current++;
    setMaskBox(box.ZERO);
    onChange?.({
      box: stateRef.current,
      mode: "cancel",
      stage: "end",
      cursor: xy.ZERO,
    });
  };

  const cancel = (): void => {
    setDragButton(null);
    dragBoundRef.current = null;
    clearSelection();
  };

  // A right click outside the mask clears the selection before a menu opens, so the
  // menu offers the selection only to a right click on it. The listener captures on the
  // window, so it runs before the handlers that open the menu. macOS and Linux open the
  // menu on the press, so a right drag can be in progress.
  useEffect(() => {
    const handler = (e: MouseEvent): void => {
      const canvas = canvasRef.current;
      const mask = maskBoxRef.current;
      if (canvas == null || box.areaIsZero(mask)) return;
      const frame = frameRef?.current ?? canvas;
      if (!(e.target instanceof Element) || !frame.contains(e.target)) return;
      const owner = e.target.closest(MENU_OWNERS);
      if (owner != null && owner !== frame && frame.contains(owner)) return;
      const canvasBox = box.construct(canvas);
      const at = xy.translate(xy.construct(e), {
        x: -box.left(canvasBox),
        y: -box.top(canvasBox),
      });
      if (!box.contains(mask, at)) clearSelection();
    };
    window.addEventListener("contextmenu", handler, { capture: true });
    return () => window.removeEventListener("contextmenu", handler, { capture: true });
  }, [onChange, frameRef]);

  Cursor.useVirtualDrag({
    ref: canvasRef,
    buttons: buttonsOf(gestures),
    targetMustBeElement: true,
    onStart: (start, _, e) => {
      setDragButton(e.button);
      handleDrag({
        stage: "start",
        box: box.construct(start),
        cursor: start,
        button: e.button,
        modifiers: e,
      });
    },
    onMove: (b, e) => {
      const button = dragButtonRef.current;
      if (button == null) return;
      handleDrag({
        stage: "during",
        box: b,
        cursor: xy.construct(e),
        button,
        modifiers: e,
      });
    },
    onEnd: (b, e) => {
      const button = dragButtonRef.current;
      // A cancel already ended the drag.
      if (button == null) return;
      if (e.type === "pointercancel") return cancel();
      setDragButton(null);
      handleDrag({
        stage: "end",
        box: b,
        cursor: xy.construct(e),
        button,
        modifiers: e,
      });
    },
  });

  useImperativeHandle(
    ref,
    () => ({
      reset: () => {
        generationRef.current++;
        setMaskBox(box.ZERO);
        setStateRef(box.DECIMAL);
        onChange?.({
          box: box.DECIMAL,
          mode: "zoomReset",
          stage: "start",
          cursor: xy.ZERO,
        });
      },
      sync: (view, selection = box.ZERO) => {
        generationRef.current++;
        setStateRef(view);
        const canvas = canvasRef.current;
        if (canvas == null || box.areaIsZero(selection)) return setMaskBox(box.ZERO);
        const canvasBox = box.construct(canvas);
        const pixels = constructScale(view, canvasBox).reverse().box(selection);
        setMaskBox(toMask(pixels, canvasBox));
      },
      masked: () => !box.areaIsZero(maskBoxRef.current),
    }),
    [onChange],
  );

  useEffect(() => {
    const handler = (e: WheelEvent): void => {
      const canvas = canvasRef.current;
      if (canvas == null) return;
      // The listener is window-level and one exists per mounted viewport, so the
      // ancestry check runs before measuring: reading the canvas box forces layout
      // and must only happen for events actually over this viewport.
      if (
        canvas !== e.target &&
        findParent(e.target as HTMLElement, (el) => el === canvas) == null
      )
        return;
      const canvasBox = box.construct(canvas);
      if (!box.contains(canvasBox, xy.construct(e))) return;
      // A mostly horizontal scroll, such as a sideways trackpad swipe, has no zoom
      // direction.
      if (Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return;
      const sf = e.deltaY < 0 ? 1 - 0.035 : 1 + 0.035;
      const s2 = constructScale(stateRef.current, canvasBox);
      const cursor = s2.pos(xy.construct(e));
      // The keys come from the last key or pointer event, not the wheel event: a
      // trackpad pinch sends wheel events that hold Control.
      const holdX = holds(ZOOM_Y_MODIFIER, modifiers.current);
      const holdY = holds(ZOOM_X_MODIFIER, modifiers.current);
      const s = scale.XY.magnify({ x: holdX ? 1 : sf, y: holdY ? 1 : sf });
      let next = s.box(stateRef.current);
      next = box.translate(next, {
        x: holdX ? 0 : cursor.x * (1 - sf),
        y: holdY ? 0 : cursor.y * (1 - sf),
      });
      generationRef.current++;
      setMaskBox(box.ZERO);
      setStateRef(next);
      onChange?.({
        stage: "end",
        box: next,
        cursor: xy.construct(e),
        mode: "zoom",
      });
    };
    window.addEventListener("wheel", handler);
    return () => window.removeEventListener("wheel", handler);
  }, [setStateRef, onChange]);

  // The cursor shows the mode that a left drag would start, while the pointer is over
  // the canvas.
  useEffect(() => {
    let over = false;
    const preview = (e: Cursor.Modifiers): void =>
      setPreviewMode(
        over ? (modeOf(gestures, LEFT_BUTTON, e) ?? defaultMode) : defaultMode,
      );
    const handleMove = (e: PointerEvent): void => {
      const canvas = canvasRef.current;
      over = canvas != null && e.target instanceof Node && canvas.contains(e.target);
      preview(e);
    };
    const reset = (): void => setPreviewMode(defaultMode);
    const listeners = new AbortController();
    const { signal } = listeners;
    window.addEventListener("pointermove", handleMove, { signal });
    window.addEventListener("keydown", preview, { signal });
    window.addEventListener("keyup", preview, { signal });
    window.addEventListener("blur", reset, { signal });
    return () => listeners.abort();
  }, [gestures, defaultMode]);

  return {
    maskBox,
    ref: canvasRef,
    mode: previewMode,
    cancel,
    cancelable: dragButton != null || !box.areaIsZero(maskBox),
  };
};

interface DragBound {
  bound: bounds.Bounds | null;
  loaded: Promise<bounds.Bounds>;
}

interface EndedDrag {
  box: box.Box;
  button: number;
  cursor: xy.XY;
  mode: GestureMode;
  canvas: box.Box;
}

// toMask returns the mask of a selection in pixels, clipped to the canvas, from the top
// left of the canvas.
const toMask = (selection: box.Box, canvas: box.Box): box.Box =>
  scale.XY.scale(canvas)
    .clamp(canvas)
    .translate({ x: -box.left(canvas), y: -box.top(canvas) })
    .box(selection);

const constructScale = (prev: box.Box, canvas: box.Box): scale.XY =>
  scale.XY.scale(canvas).clamp(canvas).scale(prev);

// clampX limits the x of b, in pixels, to bound, in the space toPixels maps from.
const clampX = (b: box.Box, toPixels: scale.XY, bound: bounds.Bounds): box.Box => {
  if (bound.lower === -Infinity && bound.upper === Infinity) return b;
  const lower = Number.isFinite(bound.lower) ? toPixels.x.pos(bound.lower) : -Infinity;
  const upper = Number.isFinite(bound.upper) ? toPixels.x.pos(bound.upper) : Infinity;
  const clamp = (x: number) => Math.min(Math.max(x, lower), upper);
  return {
    ...b,
    one: { ...b.one, x: clamp(b.one.x) },
    two: { ...b.two, x: clamp(b.two.x) },
  };
};

const handlePan = (b: box.Box, prev: box.Box, canvas: box.Box): box.Box => {
  let dims = box.signedDims(constructScale(prev, canvas).box(b));
  dims = { signedWidth: -dims.signedWidth, signedHeight: -dims.signedHeight };
  const next = scale.XY.translate(xy.construct(dims)).box(prev);
  return box.truncate(next, calculateTruncPrecision(next));
};

const fullSize = (
  threshold: dimensions.Dimensions,
  b: box.Box,
  parent: box.Box,
): box.Box => {
  const width = box.width(b);
  const height = box.height(b);
  const short = height <= threshold.height;
  const narrow = width <= threshold.width;
  // A drag under both thresholds selects the axis nearer its threshold. A click stays
  // on x, as a right click marks a point in time.
  const vertical = !isClick(b) && height * threshold.width > width * threshold.height;
  if (narrow && (!short || vertical))
    return box.construct(box.left(parent), box.top(b), box.width(parent), height);
  if (short)
    return box.construct(box.left(b), box.top(parent), width, box.height(parent));
  return b;
};
