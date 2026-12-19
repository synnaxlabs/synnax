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
  type CSSProperties,
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";

// The space kept clear between a drawing and the edge of its box, in pixels.
const INSET = 3;
const FIT = "--pluto-symbol-fit";

/**
 * PreviewBox shows a symbol drawn at its canvas size. A drawing too big for the box
 * shrinks as a whole, strokes included, so the preview keeps the canvas proportions.
 * Each drawing stands on the bottom of the box, so a row of valves shares one pipe
 * line.
 */
export const PreviewBox = ({ children }: PropsWithChildren): ReactElement => {
  const boxRef = useRef<HTMLDivElement>(null);
  const drawingRef = useRef<HTMLDivElement>(null);
  const [fit, setFit] = useState<number | null>(null);
  // The first measure runs before paint, so a cell never paints with no drawing.
  useLayoutEffect(() => {
    const box = boxRef.current;
    const drawing = drawingRef.current;
    if (box == null || drawing == null) return;
    const measure = (): void => {
      const width = drawing.offsetWidth;
      const height = drawing.offsetHeight;
      if (width === 0 || height === 0) return;
      const room = Math.min(
        (box.clientWidth - 2 * INSET) / width,
        (box.clientHeight - 2 * INSET) / height,
      );
      setFit(Math.max(0, Math.min(room, 1)));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(box);
    observer.observe(drawing);
    return () => observer.disconnect();
  }, []);
  const style = { [FIT]: fit ?? 0 } as CSSProperties;
  return (
    <div ref={boxRef} className={CSS.BE("schematic-preview", "box")}>
      <div
        ref={drawingRef}
        className={CSS.BE("schematic-preview", "drawing")}
        style={style}
      >
        {children}
      </div>
    </div>
  );
};
