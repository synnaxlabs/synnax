// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";
import { AbsoluteFill, Img, staticFile, useCurrentFrame } from "remotion";

import { crop, motionBlur, type Tracks } from "@/director";
import { Cursor } from "@/remotion/Cursor";
import { Ripple, RIPPLE_TICKS } from "@/remotion/Ripple";
import type { Meta, Timeline } from "@/timeline";

export type StudioVideoProps = {
  /** capture is the path of the capture in the public directory. */
  capture: string;
  meta: Meta;
  tracks: Tracks;
  events: Timeline["events"];
};

/**
 * StudioVideo composites one captured frame per output frame under the virtual
 * camera, then draws the synthetic cursor and click ripples in output space.
 */
export const StudioVideo = ({
  capture,
  meta,
  tracks,
  events,
}: StudioVideoProps): ReactElement => {
  const frame = useCurrentFrame();
  const idx = Math.min(frame, tracks.camera.length - 1);
  const cam = tracks.camera[idx];
  const prev = tracks.camera[Math.max(0, idx - 1)];
  const cur = tracks.cursor[Math.min(frame, tracks.cursor.length - 1)];
  const { width, height, dsf } = meta;

  const c = crop(cam, width, height);
  const scale = cam.amount * dsf;
  const name = String(Math.min(frame, meta.frames - 1)).padStart(6, "0");

  const blur = motionBlur(prev, cam, width, height, dsf);

  const toScreen = (x: number, y: number): { left: number; top: number } => ({
    left: (x - c.x) * scale,
    top: (y - c.y) * scale,
  });

  const ripples = events.filter(
    (e) => e.type === "pointerdown" && frame >= e.tick && frame < e.tick + RIPPLE_TICKS,
  );

  return (
    <AbsoluteFill style={{ backgroundColor: "black", overflow: "hidden" }}>
      {blur != null && (
        <svg width={0} height={0} style={{ position: "absolute" }}>
          {/* The linearRGB default posterizes near-black pixels into tinted blocks. */}
          <filter id="camera-blur" colorInterpolationFilters="sRGB">
            <feGaussianBlur stdDeviation={`${blur.x} ${blur.y}`} />
          </filter>
        </svg>
      )}
      <Img
        src={staticFile(`${capture}/frames/${name}.png`)}
        style={{
          position: "absolute",
          width: width * scale,
          height: height * scale,
          left: -c.x * scale,
          top: -c.y * scale,
          filter: blur != null ? "url(#camera-blur)" : undefined,
        }}
      />
      {ripples.map((e, i) => {
        if (e.type !== "pointerdown") return null;
        const pos = toScreen(e.x, e.y);
        return (
          <Ripple
            key={`${e.tick}-${i}`}
            progress={(frame - e.tick) / RIPPLE_TICKS}
            left={pos.left}
            top={pos.top}
            amount={cam.amount}
            dsf={dsf}
            theme={meta.theme}
          />
        );
      })}
      <Cursor
        {...toScreen(cur.x, cur.y)}
        scale={cur.scale}
        pressed={cur.pressed}
        dsf={dsf}
        kind={cur.kind}
        opacity={cur.opacity}
      />
    </AbsoluteFill>
  );
};
