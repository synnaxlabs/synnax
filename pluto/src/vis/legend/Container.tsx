// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/legend/Container.css";

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useCombinedRefs, useResize, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import type { Input } from "@synnaxlabs/lyra/input";
import { state } from "@synnaxlabs/lyra/state";
import { box, dimensions, location, scale, sticky, xy } from "@synnaxlabs/x";
import { type CSSProperties, type ReactElement, useRef, useState } from "react";

import { CSS } from "@/css";

export interface ContainerProps
  extends Omit<Flex.BoxProps, "onChange">, Partial<Input.OptionalControl<sticky.XY>> {
  dragEnabled?: boolean;
  initial?: sticky.XY;
  /**
   * The least distances to the left and top edges of the parent, as CSS lengths. A
   * position that is nearer to an edge draws at the distance and keeps its value. A
   * legend that does not fit past a distance draws nearer to the edge, in view.
   */
  min?: MinDistances;
}

export interface MinDistances {
  left?: string;
  top?: string;
}

const atLeast = (stored: string, min: string, size: number): string =>
  `max(${stored}, min(${min}, 100% - ${size}px))`;

const toCSS = (
  position: sticky.XY,
  size: dimensions.Dimensions,
  min: MinDistances = {},
): CSSProperties => {
  const { left, top, ...rest } = sticky.toCSS(position);
  const css: CSSProperties = { ...rest, left, top };
  if (min.top != null && top != null) css.top = atLeast(top, min.top, size.height);
  if (min.left != null && left != null) {
    css.left = atLeast(left, min.left, size.width);
    // The size decides the place, so the place must not decide the size.
    css.width = "max-content";
    css.maxWidth = `calc(100% - ${left})`;
  }
  return css;
};

const TOP_LEFT_DECIMAL = box.reRoot(box.DECIMAL, location.TOP_LEFT);

const DEFAULT_INITIAL: sticky.XY = {
  x: 0.1,
  y: 0.1,
  root: location.TOP_LEFT,
  units: { x: "decimal", y: "decimal" },
};

export const Container = ({
  className,
  value,
  onChange,
  style,
  draggable = true,
  initial = DEFAULT_INITIAL,
  min,
  ...rest
}: ContainerProps): ReactElement | null => {
  const [position, setPosition] = state.usePurePassthrough<sticky.XY>({
    value,
    onChange,
    initialValue: initial,
  });
  const positionRef = useRef<sticky.XY>(position);
  const latestRef = useSyncedRef(position);
  const disabledRef = useSyncedRef(draggable === false);
  const ref = useRef<HTMLDivElement | null>(null);
  const [size, setSize] = useState<dimensions.Dimensions>(dimensions.ZERO);
  const resizeRef = useResize((b) => setSize(box.dims(b)), { enabled: min != null });
  const refs = useCombinedRefs(ref, resizeRef);

  const mergedStyle =
    position !== null ? { ...style, ...toCSS(position, size, min) } : style;

  const calculatePosition = (drag: box.Box): sticky.XY | null => {
    if (ref.current?.parentElement == null) return positionRef.current;
    const bounds = box.construct(ref.current.parentElement);
    const decimalScale = scale.XY.scale(bounds).scale(TOP_LEFT_DECIMAL);
    const elDecimal = decimalScale.box(box.construct(ref.current));
    // Clamp the position to the bounds of the parent --along-- with the dimensions
    // of the element being dragged. This prevents the right and bottom edges from
    // going outside the parent.
    const clampScale = scale.XY.clamp(
      box.construct(box.topLeft(TOP_LEFT_DECIMAL), {
        width: 1 - box.width(elDecimal),
        height: 1 - box.height(elDecimal),
      }),
    );
    const newDecimalPos = xy.translate(
      xy.construct(positionRef.current),
      box.signedDims(decimalScale.box(drag)),
    );
    const clamped = clampScale.pos(newDecimalPos);
    if (ref.current == null || ref.current.parentElement == null)
      return positionRef.current;
    return sticky.calculate({
      position: clamped,
      element: box.construct(ref.current),
      container: bounds,
    });
  };

  const handleCursorDragStart = Cursor.useDrag({
    onStart: () => {
      positionRef.current = latestRef.current;
      // Recompute the sticky position from the new size of the parent, or the element
      // jumps when the drag starts.
      if (ref.current == null || ref.current.parentElement == null) return;
      const element = box.construct(ref.current);
      const container = box.construct(ref.current.parentElement);
      const start = sticky.toDecimal({
        position: positionRef.current,
        element,
        container,
      });
      // The element can stand at a least distance, past its position.
      if (min?.left != null) {
        const drawn = box.left(element) - box.left(container);
        start.x = Math.max(start.x, drawn / box.width(container));
      }
      if (min?.top != null) {
        const drawn = box.top(element) - box.top(container);
        start.y = Math.max(start.y, drawn / box.height(container));
      }
      positionRef.current = {
        ...start,
        root: location.TOP_LEFT,
        units: { x: "decimal", y: "decimal" },
      };
    },
    onMove: (box: box.Box) => {
      if (disabledRef.current) return;
      const pos = calculatePosition(box);
      if (pos !== null) setPosition(pos);
    },
  });

  return (
    <Flex.Box
      className={CSS.cls(className, CSS.B("legend"), Cursor.DRAG_CLASS)}
      bordered
      style={mergedStyle}
      onPointerDown={draggable ? handleCursorDragStart : undefined}
      borderColor={5}
      ref={refs}
      background={1}
      {...rest}
    />
  );
};
Container.displayName = "Legend.Container";
