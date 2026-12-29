// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type ReactElement, useEffect, useRef } from "react";

import { type Column, sample } from "@/components/customers/signal";

const TRACES = 46;
const STEP = 3;
/** The content width of the page, which the columns share. */
const MAX_WIDTH = 1300;
/** When the logos stack, they no longer sit under their peaks. */
const STACKED = "(width <= 900px)";
/** The share of the ribbon on screen that starts the draw-in. */
const START_RATIO = 0.35;
const LINK = "55, 116, 208";
const DRAW_SECONDS = 2.2;
/** A longer gap between frames is a pause, off screen or in a hidden tab. */
const MAX_FRAME_SECONDS = 0.1;
const REDUCED_MOTION = "(prefers-reduced-motion: reduce)";

interface SignalFieldProps {
  /** The color of each peak, as `r, g, b`, from left to right. */
  colors: string[];
}

/**
 * Draws a ribbon of live traces that rises into one peak per customer. The peak under
 * the pointer grows. The ribbon holds still when the visitor prefers reduced motion.
 */
export const SignalField = ({ colors }: SignalFieldProps): ReactElement => {
  const canvasRef = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    const ctx = canvas?.getContext("2d");
    const field = canvas?.closest<HTMLElement>(".customers-field");
    if (canvas == null || ctx == null || field == null) return;

    const still = window.matchMedia(REDUCED_MOTION).matches;
    let width = 0;
    let height = 0;
    let columns: Column[] = [];
    let gradient: CanvasGradient;
    let active = -1;
    let frame = 0;
    let elapsed = 0;
    let last: number | undefined;

    const layout = (): void => {
      width = canvas.offsetWidth;
      height = canvas.offsetHeight;
      const ratio = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = width * ratio;
      canvas.height = height * ratio;
      ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
      const content = Math.min(width, MAX_WIDTH) / width;
      const half = content / colors.length / 2;
      columns = colors.map((_, i) => ({
        center: 0.5 - content / 2 + half * (2 * i + 1),
        half,
        gain: columns[i]?.gain ?? 1,
      }));
      gradient = ctx.createLinearGradient(0, 0, width, 0);
      gradient.addColorStop(0, `rgba(${LINK}, 0)`);
      columns.forEach(({ center }, i) => {
        gradient.addColorStop(center - half * 0.98, `rgba(${LINK}, 0.55)`);
        gradient.addColorStop(center - half * 0.42, `rgb(${colors[i]})`);
        gradient.addColorStop(center + half * 0.36, `rgb(${colors[i]})`);
      });
      gradient.addColorStop(Math.min(1, 0.5 + content / 2), `rgba(${LINK}, 0.55)`);
      gradient.addColorStop(1, `rgba(${LINK}, 0)`);
    };

    const draw = (t: number, drawn: number): void => {
      ctx.clearRect(0, 0, width, height);
      ctx.strokeStyle = gradient;
      ctx.lineJoin = "round";
      const floor = height * 0.86;
      const spread = height * 0.3;
      const peak = height * 0.53;
      for (let i = TRACES - 1; i >= 0; i--) {
        const depth = i / (TRACES - 1);
        const y = floor - depth * spread;
        // Each trace starts a little after the one in front of it.
        const end = width * Math.min(1, Math.max(0, drawn * 1.3 - depth * 0.3));
        ctx.globalAlpha = 0.3 + 0.55 * (1 - depth) ** 1.4;
        ctx.lineWidth = i === 0 ? 1.6 : 1;
        ctx.beginPath();
        ctx.moveTo(0, y - sample(columns, 0, t, depth) * peak);
        for (let x = STEP; x <= end; x += STEP)
          ctx.lineTo(x, y - sample(columns, x / width, t, depth) * peak);
        ctx.stroke();
      }
    };

    const tick = (now: number): void => {
      elapsed += Math.min((now - (last ?? now)) / 1000, MAX_FRAME_SECONDS);
      last = now;
      columns.forEach((column, i) => {
        const target = active === -1 ? 1 : i === active ? 1.08 : 0.5;
        column.gain += (target - column.gain) * 0.08;
      });
      draw(elapsed, 1 - (1 - Math.min(1, elapsed / DRAW_SECONDS)) ** 3);
      frame = requestAnimationFrame(tick);
    };

    const onMove = (e: PointerEvent): void => {
      if (window.matchMedia(STACKED).matches) return;
      const x = (e.clientX - canvas.getBoundingClientRect().left) / width;
      active = columns.findIndex(({ center, half }) => Math.abs(x - center) <= half);
    };
    const onLeave = (): void => {
      active = -1;
    };
    const resize = new ResizeObserver(() => {
      layout();
      if (still) draw(0, 1);
    });
    layout();
    resize.observe(canvas);
    if (still) return () => resize.disconnect();

    const visible = new IntersectionObserver(
      (entries) => {
        const { isIntersecting, intersectionRatio } = entries[entries.length - 1];
        cancelAnimationFrame(frame);
        if (isIntersecting && (last != null || intersectionRatio >= START_RATIO))
          frame = requestAnimationFrame(tick);
      },
      { threshold: [0, START_RATIO] },
    );
    visible.observe(canvas);
    field.addEventListener("pointermove", onMove);
    field.addEventListener("pointerleave", onLeave);
    return () => {
      cancelAnimationFrame(frame);
      visible.disconnect();
      resize.disconnect();
      field.removeEventListener("pointermove", onMove);
      field.removeEventListener("pointerleave", onLeave);
    };
  }, [colors]);

  return <canvas ref={canvasRef} className="signal-field" aria-hidden="true" />;
};
