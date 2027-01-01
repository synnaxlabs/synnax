// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/toolbar/PreviewBox.css";

import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
} from "react";

import { CSS } from "@/platform/css";

// The space kept clear between a drawing and the edge of its box, in pixels.
const INSET = 3;
const FIT = "--pluto-symbol-fit";

/**
 * PreviewBox shows a symbol drawn at its canvas size. A drawing too big for the box
 * shrinks as a whole, strokes included, so the preview keeps the canvas proportions.
 * Each drawing stands on the bottom of the box, so a row of valves shares one pipe
 * line. A drawing takes no pointer or focus, so the cell around it gets each press.
 */
export const PreviewBox = ({ children }: PropsWithChildren): ReactElement => {
  const boxRef = useRef<HTMLDivElement>(null);
  const drawingRef = useRef<HTMLDivElement>(null);
  // The observer reports every size from the one layout of its frame, before that
  // frame paints. A read of a size here would force a layout for each cell, and a
  // list draws hundreds of cells at once.
  useLayoutEffect(() => {
    const box = boxRef.current;
    const drawing = drawingRef.current;
    if (box == null || drawing == null) return;
    const sizes = new Map<Element, ResizeObserverSize>();
    const observer = new ResizeObserver((entries) => {
      for (const e of entries) sizes.set(e.target, e.borderBoxSize[0]);
      const room = sizes.get(box);
      const drawn = sizes.get(drawing);
      if (room == null || drawn == null) return;
      if (drawn.inlineSize === 0 || drawn.blockSize === 0) return;
      const fit = Math.min(
        (room.inlineSize - 2 * INSET) / drawn.inlineSize,
        (room.blockSize - 2 * INSET) / drawn.blockSize,
      );
      drawing.style.setProperty(FIT, String(Math.max(0, Math.min(fit, 1))));
    });
    observer.observe(box);
    observer.observe(drawing);
    return () => observer.disconnect();
  }, []);
  return (
    <div ref={boxRef} className={CSS.BE("schematic-preview", "box")}>
      <div ref={drawingRef} className={CSS.BE("schematic-preview", "drawing")} inert>
        {children}
      </div>
    </div>
  );
};
