// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/video/Strip.css";

import { useCombinedRefs } from "@synnaxlabs/lyra/hooks";
import { stopPropagation } from "@synnaxlabs/lyra/util";
import type { box } from "@synnaxlabs/x";
import { type PointerEvent, type ReactElement, type RefObject, useEffect } from "react";

import type { Aether } from "@/aether";
import { CSS } from "@/css";
import type { video } from "@/video/aether";
import { Canvas } from "@/vis/canvas";

export interface StripProps {
  /** Gets the element that the worker draws over. */
  trackRef: RefObject<HTMLDivElement | null>;
  /** The height that the worker needs, in pixels. */
  height: number;
  methods: Pick<
    Aether.UseLifecycleReturn<
      typeof video.videoStateZ,
      typeof video.videoMethodsZ
    >["methods"],
    "dragStrip" | "releaseStrip" | "hoverStrip" | "wheelStrip"
  >;
  /** Called when the element resizes, but not when it only moves. */
  onRegionChange: (region: box.Box) => void;
}

const HEIGHT = CSS.variable("video-strip-height");

const xOf = (e: { clientX: number }, el: Element): number =>
  e.clientX - el.getBoundingClientRect().left;

/** Takes the pointer of the time strip that the worker draws. */
export const Strip = ({
  trackRef,
  height,
  methods,
  onRegionChange,
}: StripProps): ReactElement => {
  const ref = useCombinedRefs(trackRef, Canvas.useRegion(onRegionChange));
  const { wheelStrip } = methods;
  useEffect(() => {
    const el = trackRef.current;
    if (el == null) return;
    const handleWheel = (e: WheelEvent): void => {
      e.preventDefault();
      wheelStrip(xOf(e, el), e.deltaX, e.deltaY);
    };
    // React registers wheel listeners passively, so onWheel cannot stop the scroll.
    el.addEventListener("wheel", handleWheel, { passive: false });
    return () => el.removeEventListener("wheel", handleWheel);
  }, [trackRef, wheelStrip]);
  const handleRelease = (e: PointerEvent<HTMLDivElement>): void => {
    if (!e.currentTarget.hasPointerCapture(e.pointerId)) return;
    methods.releaseStrip(xOf(e, e.currentTarget));
  };
  return (
    <div className={CSS.B("video-strip")} onDoubleClick={stopPropagation}>
      <div
        ref={ref}
        role="group"
        aria-label="Recorded video"
        className={CSS.BE("video-strip", "track")}
        style={{ [HEIGHT]: `${height}px` }}
        onPointerDown={(e) => {
          if (e.button !== 0) return;
          e.currentTarget.setPointerCapture(e.pointerId);
          methods.dragStrip(xOf(e, e.currentTarget));
        }}
        onPointerMove={(e) => {
          const x = xOf(e, e.currentTarget);
          if (e.currentTarget.hasPointerCapture(e.pointerId)) methods.dragStrip(x);
          else methods.hoverStrip(x);
        }}
        onPointerUp={handleRelease}
        onPointerCancel={handleRelease}
        onPointerLeave={() => methods.hoverStrip(null)}
      />
    </div>
  );
};
