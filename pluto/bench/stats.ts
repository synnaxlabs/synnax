// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** A random number generator that returns values in [0, 1). */
export type Random = () => number;

/**
 * @returns a generator that gives the same values for the same start, so a report can
 * be made again from its samples (mulberry32).
 */
export const createRandom = (start: number): Random => {
  let state = start >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
};

/** @returns the median of the values, or NaN for no values. */
export const median = (values: number[]): number => {
  if (values.length === 0) return NaN;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 === 1 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
};

/** @returns the value at the fraction q of the sorted values, between neighbors. */
export const quantile = (values: number[], q: number): number => {
  if (values.length === 0) return NaN;
  const sorted = [...values].sort((a, b) => a - b);
  const pos = (sorted.length - 1) * q;
  const lower = Math.floor(pos);
  const upper = Math.ceil(pos);
  return sorted[lower] + (sorted[upper] - sorted[lower]) * (pos - lower);
};

// The coefficients of erfc, lowest power first (Numerical Recipes, erfcc).
const ERFC = [
  -1.26551223, 1.00002368, 0.37409196, 0.09678418, -0.18628806, 0.27886807,
  -1.13520398, 1.48851587, -0.82215223, 0.17087277,
];

// erfc has a fractional error under 1.2e-7.
const erfc = (x: number): number => {
  const z = Math.abs(x);
  const t = 1 / (1 + 0.5 * z);
  let poly = 0;
  for (let i = ERFC.length - 1; i >= 0; i--) poly = poly * t + ERFC[i];
  const r = t * Math.exp(-z * z + poly);
  return x >= 0 ? r : 2 - r;
};

/** The result of a Mann-Whitney U test of two samples. */
export interface UTest {
  /** U of the first sample: the count of pairs in which it is larger, ties as half. */
  u: number;
  /** The two-sided p value. */
  p: number;
}

/**
 * Tests whether two samples come from one distribution, with the normal approximation,
 * the tie correction, and the continuity correction. The p value is two-sided.
 */
export const mannWhitney = (a: number[], b: number[]): UTest => {
  const n1 = a.length;
  const n2 = b.length;
  const all = [
    ...a.map((v) => ({ v, first: true })),
    ...b.map((v) => ({ v, first: false })),
  ].sort((x, y) => x.v - y.v);
  const n = all.length;
  let rankSum = 0;
  let ties = 0;
  for (let i = 0; i < n; ) {
    let j = i;
    while (j + 1 < n && all[j + 1].v === all[i].v) j++;
    const rank = (i + j + 2) / 2;
    const t = j - i + 1;
    ties += t * t * t - t;
    for (let k = i; k <= j; k++) if (all[k].first) rankSum += rank;
    i = j + 1;
  }
  const u = rankSum - (n1 * (n1 + 1)) / 2;
  const mean = (n1 * n2) / 2;
  const variance = ((n1 * n2) / 12) * (n + 1 - ties / (n * (n - 1)));
  if (variance <= 0) return { u, p: 1 };
  const z = (Math.abs(u - mean) - 0.5) / Math.sqrt(variance);
  return { u, p: Math.min(1, erfc(z / Math.SQRT2)) };
};

/** An interval on the ratio of the medians of two samples. */
export interface RatioInterval {
  /** median(b) / median(a). */
  ratio: number;
  low: number;
  high: number;
}

const resample = (values: number[], random: Random): number[] =>
  values.map(() => values[Math.floor(random() * values.length)]);

/**
 * @returns the ratio median(b) / median(a) with its 95% bootstrap interval, from
 * resamples of each sample with replacement.
 */
export const ratioInterval = (
  a: number[],
  b: number[],
  random: Random,
  resamples = 10_000,
): RatioInterval => {
  const ratios = new Array<number>(resamples);
  for (let i = 0; i < resamples; i++)
    ratios[i] = median(resample(b, random)) / median(resample(a, random));
  return {
    ratio: median(b) / median(a),
    low: quantile(ratios, 0.025),
    high: quantile(ratios, 0.975),
  };
};

/** The arm a pass serves: a is the base build, and b is the head build. */
export type Arm = "a" | "b";

/**
 * @returns the order of the two arms in each of the pairs: half the pairs take a then
 * b, and the rest take b then a, in a random sequence.
 */
export const pairOrder = (pairs: number, random: Random): Array<[Arm, Arm]> => {
  const order: Array<[Arm, Arm]> = [];
  for (let i = 0; i < pairs; i++) order.push(i % 2 === 0 ? ["a", "b"] : ["b", "a"]);
  if (pairs % 2 === 1 && random() < 0.5) order[pairs - 1] = ["b", "a"];
  for (let i = order.length - 1; i > 0; i--) {
    const j = Math.floor(random() * (i + 1));
    [order[i], order[j]] = [order[j], order[i]];
  }
  return order;
};

/** The p value under which a difference counts. */
export const ALPHA = 0.01;

/** What a comparison of a time found. */
export type Verdict = "slower" | "faster" | "no change";

export interface Comparison extends RatioInterval, UTest {
  medianA: number;
  medianB: number;
  verdict: Verdict;
}

/**
 * Compares the times of b with the times of a. b is slower or faster only when the U
 * test gives p under {@link ALPHA}, the interval leaves out 1, and the ratio moves
 * further from 1 than the host's noise floor.
 * @param floor - The largest |ratio - 1| that the host's A/A check found.
 */
export const compare = (
  a: number[],
  b: number[],
  floor: number,
  random: Random,
): Comparison => {
  const test = mannWhitney(a, b);
  const interval = ratioInterval(a, b, random);
  let verdict: Verdict = "no change";
  const beyond = Math.abs(interval.ratio - 1) > floor;
  if (test.p < ALPHA && beyond && interval.low > 1) verdict = "slower";
  else if (test.p < ALPHA && beyond && interval.high < 1) verdict = "faster";
  return { ...test, ...interval, medianA: median(a), medianB: median(b), verdict };
};

/**
 * @returns true when the counts of the two arms differ. Counts such as draws and
 * uploads come from work, not from timing, so any difference is a change in behavior.
 */
export const countsDiffer = (a: number[], b: number[]): boolean =>
  median(a) !== median(b);

/** The largest noise floor of a measure at which a host can still compare builds. */
export const FLOOR_LIMIT = 0.05;

/** One comparison of a build with itself. */
export interface AAResult {
  measure: string;
  ratio: number;
  p: number;
}

export interface AACheck {
  /** The largest |ratio - 1| of each measure, over every case and renderer. */
  floors: Record<string, number>;
  /** The fraction of comparisons with p under {@link ALPHA}. */
  falseRate: number;
  /** The measures whose floor is above {@link FLOOR_LIMIT}. */
  noisyMeasures: string[];
  /** True when the host is too noisy to compare builds. */
  noisy: boolean;
}

/**
 * Reads the comparisons of a build with itself. The host is too noisy when a measure
 * moves more than {@link FLOOR_LIMIT}, or more than 1 in 100 comparisons gives p under
 * {@link ALPHA}.
 */
export const checkAA = (results: AAResult[]): AACheck => {
  const floors: Record<string, number> = {};
  for (const { measure, ratio } of results)
    if (Number.isFinite(ratio))
      floors[measure] = Math.max(floors[measure] ?? 0, Math.abs(ratio - 1));
  const falses = results.filter((r) => r.p < ALPHA).length;
  const falseRate = results.length === 0 ? 0 : falses / results.length;
  const noisyMeasures = Object.keys(floors).filter((m) => floors[m] > FLOOR_LIMIT);
  return {
    floors,
    falseRate,
    noisyMeasures,
    noisy: noisyMeasures.length > 0 || falseRate > 0.01,
  };
};
