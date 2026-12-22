// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** The height of a trace at `u`, from -1 to 1 across its column, at `t` seconds. */
type Waveform = (u: number, t: number, depth: number) => number;

const bell = (u: number, width: number): number => Math.exp(-((u / width) ** 2));

const smoothstep = (from: number, to: number, x: number): number => {
  const s = Math.min(1, Math.max(0, (x - from) / (to - from)));
  return s * s * (3 - 2 * s);
};

/** The beating harmonics of a spinning turbine. */
const turbine: Waveform = (u, t, depth) => {
  const phase = u * 24 - t * 2.4 + depth * 2.2;
  const blades = 0.5 + 0.5 * Math.sin(phase);
  const beat = 0.72 + 0.28 * Math.sin(u * 5 + t * 0.7 + depth * 3);
  return bell(u, 0.62) * (0.42 + 0.58 * blades * beat);
};

/** A microwave pulse that drives a qubit: a carrier inside a Gaussian envelope. */
const pulse: Waveform = (u, t, depth) => {
  const carrier = Math.cos(u * 34 - t * 1.6 + depth * 5);
  return bell(u, 0.4) * (0.5 + 0.5 * carrier) + bell(u, 0.7) * 0.12;
};

/** The thrust of a solid motor: a sharp rise, a plateau, and a tail-off. */
const thrust: Waveform = (u, t, depth) => {
  const burn = smoothstep(-0.62, -0.42, u) * (1 - smoothstep(0.3, 0.72, u));
  const chug = 0.014 * Math.sin(u * 46 - t * 5 + depth * 9);
  return burn * (0.8 + 0.16 * Math.sin((u + 0.4) * 2.6) + chug);
};

/** An ignition spike that decays through its ringing. */
const ignition: Waveform = (u, t, depth) => {
  const rise = smoothstep(-0.5, -0.34, u);
  const decay = Math.exp(-Math.max(0, u + 0.34) * 2.6);
  const ring = 0.74 + 0.26 * Math.cos((u + 0.34) * 26 - t * 1.8 + depth * 3);
  return rise * decay * ring * (1 - smoothstep(0.6, 1, u)) * 0.98;
};

export const WAVEFORMS: readonly Waveform[] = [turbine, pulse, thrust, ignition];

/** The slow swell that every trace rides on between the customers. */
const swell = (x: number, t: number, depth: number): number =>
  0.05 * Math.sin(x * 9 + depth * 4 - t * 0.5) +
  0.03 * Math.sin(x * 21 - depth * 7 + t * 0.35);

export interface Column {
  /** The center of the column and half its width, as fractions of the canvas width. */
  center: number;
  half: number;
  /** Scales the height of the waveform. */
  gain: number;
}

/**
 * Returns the height of one trace, with 1 as a full peak. `x` runs from 0 to 1 across
 * the canvas, and `depth` from 0 at the front trace to 1 at the back one.
 */
export const sample = (
  columns: readonly Column[],
  x: number,
  t: number,
  depth: number,
): number => {
  // The middle traces rise highest, so the peaks read as solid shapes.
  const body = Math.sin(Math.PI * (0.12 + 0.76 * depth)) ** 2;
  let height = swell(x, t, depth);
  columns.forEach(({ center, half, gain }, i) => {
    const u = (x - center) / half;
    if (Math.abs(u) < 1.6) height += WAVEFORMS[i](u, t, depth) * gain * body;
  });
  return height;
};
