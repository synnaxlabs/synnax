// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/crop/Crop.css";

import { bounds, box, type dimensions, xy } from "@synnaxlabs/x";
import {
  type KeyboardEvent,
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { Button } from "@/button";
import { contain, type Square } from "@/crop/square";
import { CSS } from "@/css";
import { Cursor } from "@/cursor";
import { Flex } from "@/flex";
import { useCombinedRefs, useResize, useSyncedRef } from "@/hooks";
import { Icon } from "@/icon";
import { Input } from "@/input";

/** An image that a canvas can draw, with its size in pixels. */
export type Image = CanvasImageSource & dimensions.Dimensions;

export interface CropProps extends PropsWithChildren {
  image: Image;
  /** The region of the image to keep. */
  value: Square;
  onChange: (value: Square) => void;
  /**
   * The side of the picture that the caller makes from the square, in pixels. A zoom
   * stops where the square has fewer pixels than that, but always reaches three times.
   */
  outputSide: number;
  /** Names the image to assistive technology. */
  label: string;
}

/** The part of the stage's shorter side that the frame takes. */
const FRAME = 0.86;
const MIN_ZOOM_RANGE = 3;
/** The part of the zoom range that one press of a zoom button or key covers. */
const ZOOM_STEP = 0.1;
const WHEEL_SPEED = 0.002;
// A trackpad pinch sends smaller deltas than a wheel.
const PINCH_SPEED = 0.01;
// A browser reports a wheel turned with Ctrl held as a pinch with a large delta. This
// bound makes one such notch zoom as far as a notch without Ctrl.
const PINCH_BOUNDS = bounds.construct(-20, 20);
const WHEEL_LINE = 16;
const FRAME_CENTER: xy.XY = { x: 0.5, y: 0.5 };

/** WebKit sends these events for a trackpad pinch. Other engines send a wheel event. */
interface GestureEvent extends Event, xy.Client {
  scale: number;
}

/**
 * Picks a square region of an image. The square stays in place, and the image moves and
 * zooms under it by pointer, wheel, pinch, slider, or keys. The children go beside the
 * zoom controls.
 */
export const Crop = ({
  image,
  value,
  onChange,
  outputSide,
  label,
  children,
}: CropProps): ReactElement => {
  const stageRef = useRef<HTMLDivElement>(null);
  const frameRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [stage, setStage] = useState<dimensions.Dimensions>({ width: 0, height: 0 });
  // The offset sizes ignore the scale of a dialog's entrance animation.
  const resizeRef = useResize<HTMLDivElement>((_, { offsetWidth, offsetHeight }) =>
    setStage({ width: offsetWidth, height: offsetHeight }),
  );
  const combinedRef = useCombinedRefs(stageRef, resizeRef);
  const frameSide = Math.min(stage.width, stage.height) * FRAME;

  useLayoutEffect(() => {
    const canvas = canvasRef.current;
    if (canvas == null || frameSide === 0) return;
    const ratio = window.devicePixelRatio;
    canvas.width = Math.round(stage.width * ratio);
    canvas.height = Math.round(stage.height * ratio);
    const ctx = canvas.getContext("2d");
    if (ctx == null) return;
    const scale = frameSide / value.side;
    ctx.imageSmoothingQuality = "high";
    ctx.scale(ratio, ratio);
    ctx.drawImage(
      image,
      (stage.width - frameSide) / 2 - value.x * scale,
      (stage.height - frameSide) / 2 - value.y * scale,
      image.width * scale,
      image.height * scale,
    );
  }, [image, value, stage, frameSide]);

  const valueRef = useSyncedRef(value);
  const change = (next: Square): void => {
    const contained = contain(image, next);
    // Two events can come before the next render, and the second builds on the first.
    valueRef.current = contained;
    onChange(contained);
  };

  /** Finds a point of the screen in the frame, whose corners are (0, 0) and (1, 1). */
  const inFrame = (client: xy.XY): xy.XY => {
    if (frameRef.current == null) return FRAME_CENTER;
    const b = box.construct(frameRef.current);
    return {
      x: (client.x - box.left(b)) / box.width(b),
      y: (client.y - box.top(b)) / box.height(b),
    };
  };

  const upper = Math.min(image.width, image.height);
  const sides = { lower: Math.min(upper / MIN_ZOOM_RANGE, outputSide), upper };
  // Each step along the slider zooms by the same factor.
  const range = Math.log(sides.upper / sides.lower);
  const zoomOf = (side: number): number => Math.log(sides.upper / side) / range;

  /** Resizes the square. The part of the image at a point of the frame stays there. */
  const resize = (side: number, at: xy.XY = FRAME_CENTER): void => {
    const { x, y, side: prev } = valueRef.current;
    const next = bounds.clamp(sides, side);
    change({ x: x + at.x * (prev - next), y: y + at.y * (prev - next), side: next });
  };
  const setZoom = (zoom: number): void => resize(sides.upper * Math.exp(-zoom * range));
  const stepZoom = (steps: number): void =>
    setZoom(zoomOf(valueRef.current.side) + steps * ZOOM_STEP);
  const zoomByRef = useSyncedRef((factor: number, client: xy.XY): void =>
    resize(valueRef.current.side / factor, inFrame(client)),
  );

  useEffect(() => {
    const el = stageRef.current;
    if (el == null) return;
    const handleWheel = (e: WheelEvent): void => {
      e.preventDefault();
      // A mostly horizontal scroll, such as a sideways trackpad swipe, has no zoom
      // direction.
      if (Math.abs(e.deltaY) <= Math.abs(e.deltaX)) return;
      const delta =
        e.deltaMode === WheelEvent.DOM_DELTA_LINE ? e.deltaY * WHEEL_LINE : e.deltaY;
      const zoom = e.ctrlKey
        ? bounds.clamp(PINCH_BOUNDS, delta) * PINCH_SPEED
        : delta * WHEEL_SPEED;
      zoomByRef.current(Math.exp(-zoom), xy.construct(e));
    };
    let last = 1;
    const handleGestureStart = (e: Event): void => {
      e.preventDefault();
      last = 1;
    };
    const handleGestureChange = (e: Event): void => {
      e.preventDefault();
      const gesture = e as GestureEvent;
      zoomByRef.current(gesture.scale / last, xy.construct(gesture));
      last = gesture.scale;
    };
    const listeners = new AbortController();
    const { signal } = listeners;
    // React listens for wheel events passively, and a passive listener cannot stop the
    // page from zooming.
    el.addEventListener("wheel", handleWheel, { signal, passive: false });
    el.addEventListener("gesturestart", handleGestureStart, { signal });
    el.addEventListener("gesturechange", handleGestureChange, { signal });
    return () => listeners.abort();
  }, []);

  // The point of the image that the pointer holds.
  const heldRef = useRef<xy.XY>(xy.ZERO);
  Cursor.useVirtualDrag({
    ref: stageRef,
    onStart: (client) => {
      const { x, y, side } = valueRef.current;
      const at = inFrame(client);
      heldRef.current = { x: x + at.x * side, y: y + at.y * side };
    },
    onMove: (_, e) => {
      const { side } = valueRef.current;
      const at = inFrame(xy.construct(e));
      const { x, y } = heldRef.current;
      change({ x: x - at.x * side, y: y - at.y * side, side });
    },
  });

  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>): void => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    const step = Cursor.keyStep(e);
    if (step != null) {
      const { x, y, side } = valueRef.current;
      const horizontal = e.key === "ArrowLeft" || e.key === "ArrowRight";
      // The image moves the way the arrow points, so the square moves the other way.
      if (horizontal) change({ x: x - step * side, y, side });
      else change({ x, y: y + step * side, side });
    } else if (e.key === "+" || e.key === "=") stepZoom(1);
    else if (e.key === "-") stepZoom(-1);
    else return;
    e.preventDefault();
  };

  const frameStyle: CSS.VarProperties = { "--pluto-crop-frame-side": `${frameSide}px` };
  return (
    <Flex.Box y gap="large" className={CSS.B("crop")}>
      <div
        ref={combinedRef}
        className={CSS.BE("crop", "stage")}
        role="group"
        aria-label={label}
        tabIndex={0}
        onKeyDown={handleKeyDown}
      >
        <canvas ref={canvasRef} className={CSS.BE("crop", "image")} />
        <div ref={frameRef} className={CSS.BE("crop", "frame")} style={frameStyle} />
      </div>
      <Flex.Box x align="center" gap="medium">
        <Button.Button
          variant="text"
          tooltip="Zoom out"
          aria-label="Zoom out"
          onClick={() => stepZoom(-1)}
        >
          <Icon.Subtract />
        </Button.Button>
        <Input.Slider
          label="Zoom"
          className={CSS.BE("crop", "slider")}
          value={zoomOf(value.side)}
          onChange={setZoom}
          valueText={`${(sides.upper / value.side).toFixed(1)} times`}
        />
        <Button.Button
          variant="text"
          tooltip="Zoom in"
          aria-label="Zoom in"
          onClick={() => stepZoom(1)}
        >
          <Icon.Add />
        </Button.Button>
        {children}
      </Flex.Box>
    </Flex.Box>
  );
};
