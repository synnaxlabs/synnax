// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, framer, Synnax } from "@synnaxlabs/client";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import {
  errors,
  Size,
  sleep,
  TimeRange,
  TimeSpan,
  type TimeStamp,
} from "@synnaxlabs/x";
import { useEffect, useState } from "react";

import {
  binsOf,
  type Step,
  stepOf,
  toTimeRange,
  type View,
} from "@/platform/saved-data/time";

/**
 * @returns the time from the first saved sample of the channels to the last, or
 * undefined when they hold no data.
 */
export const storedIn = ({ channels }: framer.DiskUsage): TimeRange | undefined => {
  const stored = channels.flatMap(({ stored }) => stored ?? []);
  if (stored.length === 0) return undefined;
  return stored.reduce((all, r) => TimeRange.merge(all, r));
};

const LIVE = TimeSpan.seconds(15);

/** Whether the newest sample is new enough that more are likely to come. */
export const isLive = (stored: TimeRange, now: TimeStamp): boolean =>
  stored.end.span(now).lessThan(LIVE);

/** Names a size that comes from a sum or a rate, so it can hold a part of a byte. */
export const nameSize = (size: number): string =>
  new Size(Math.round(size)).toString("semantic");

/**
 * Puts the largest first. Sizes that read the same are equal, so that channels that
 * record together do not trade places with each sample.
 */
export const compareSizes = (a: number, b: number): number =>
  nameSize(a) === nameSize(b) ? 0 : b - a;

/** A stretch of time whose data the bars measure apart from the rest. */
export interface Piece extends View {
  kind: string;
}

/** The size of the data in one step of time. */
export interface Bar extends View {
  size: number;
  /** The part of size that is of each kind. */
  parts: ReadonlyMap<string, number>;
}

export interface Bars {
  step: Step;
  bars: Bar[];
}

/** Loads the bars of a view that is width pixels wide. */
export const loadBars = async (
  client: Synnax,
  channels: channel.Key[],
  view: View,
  width: number,
  pieces: Piece[],
): Promise<Bars> => {
  const step = stepOf(view, width);
  const bins = binsOf(view, step);
  // The bars at the ends can pass the view.
  const [from, to] = [bins[0].start, bins.at(-1)!.end];
  // A piece is often shorter than a bar, so each bar also asks for its parts.
  const parts = pieces.flatMap(({ start, end, kind }) =>
    end <= from || start >= to
      ? []
      : bins.flatMap((bin, i) => {
          const part = {
            start: Math.max(bin.start, start),
            end: Math.min(bin.end, end),
          };
          return part.end > part.start ? [{ bin: i, kind, part }] : [];
        }),
  );
  const { timeRanges } = await client.diskUsage(channels, [
    ...bins.map(toTimeRange),
    ...parts.map(({ part }) => toTimeRange(part)),
  ]);
  const sizes = bins.map(() => new Map<string, number>());
  parts.forEach(({ bin, kind }, i) => {
    const size = timeRanges[bins.length + i].valueOf();
    if (size > 0) sizes[bin].set(kind, (sizes[bin].get(kind) ?? 0) + size);
  });
  return {
    step,
    bars: bins.map((bin, i) => ({
      ...bin,
      size: timeRanges[i].valueOf(),
      parts: sizes[i],
    })),
  };
};

// A zoom, a pan, or a drag changes the key many times a second.
const SETTLE = TimeSpan.milliseconds(60);

export interface Loaded<T> {
  /** The newest answer. While a load is under way, that of an earlier key. */
  value?: T;
  /** The newest answer. Unlike value, it stays when a later load fails. */
  last?: T;
  /** Whether value is the answer for the key now. */
  current: boolean;
  /** Why the newest load for the key now failed. After a refresh, value stays. */
  error?: Error;
  retry: () => void;
}

export interface UpdatableLoaded<T> extends Loaded<T> {
  /** Takes a newer answer for the key now, which the caller read itself. */
  update: (value: T) => void;
}

interface Answer<T> {
  key: string;
  version?: string;
  /** When it came, in the milliseconds of performance.now. */
  at: number;
  /** How many milliseconds the load took. */
  took: number;
  value?: T;
  last?: T;
  error?: Error;
}

const answer = async <T>(
  key: string,
  version: string | undefined,
  load: () => Promise<T>,
): Promise<Answer<T>> => {
  const start = performance.now();
  const end = () => {
    const at = performance.now();
    return { key, version, at, took: at - start };
  };
  try {
    const value = await load();
    return { ...end(), value, last: value };
  } catch (e) {
    return { ...end(), error: errors.fromUnknown(e) };
  }
};

/** @returns the answer for a value that came now, without a load. */
const answerNow = <T>(
  key: string,
  version: string | undefined,
  value: T,
): Omit<Answer<T>, "took"> => ({
  key,
  version,
  at: performance.now(),
  value,
  last: value,
});

/** Adds to a failed answer what stays of the one before it. */
const keep = <T>(failed: Answer<T>, prev?: Answer<T>): Answer<T> => {
  const same = prev?.key === failed.key && prev.version === failed.version;
  return { ...failed, value: same ? prev.value : undefined, last: prev?.last };
};

/** @returns how long to wait after an answer, from how long its load took. */
export type Pause = (took: TimeSpan) => TimeSpan;

export interface LoadOptions {
  /**
   * How long after each answer to load again. Absent for never. When it comes back, as
   * with a tab that shows again, an answer that is older loads at once.
   */
  refresh?: TimeSpan | Pause;
  /** Loads again when it changes. The answer stays current until the next one comes. */
  version?: string;
  /** Loads again when it changes. As in a refresh, a failed load keeps the value. */
  revision?: string;
}

/**
 * Loads a value for each key that settles, and keeps the last one while the next one
 * loads. Nothing outlives the component, because the size of saved data changes with
 * every write. A null key loads nothing.
 */
export const useLoaded = <T>(
  key: string | null,
  load: () => Promise<T>,
  { refresh, version, revision }: LoadOptions = {},
): UpdatableLoaded<T> => {
  const [state, setState] = useState<Answer<T>>();
  const [attempt, setAttempt] = useState(0);
  useAsyncEffect(
    async (signal) => {
      if (key == null) {
        setState(undefined);
        return;
      }
      await sleep.sleep(SETTLE);
      if (signal.aborted) return;
      const next = await answer(key, version, load);
      if (signal.aborted) return;
      setState((prev) => (next.error == null ? next : keep(next, prev)));
    },
    [key, attempt, version, revision],
  );
  const retry = () => setAttempt((n) => n + 1);
  const update = (value: T) => {
    if (key == null) return;
    const next = answerNow(key, version, value);
    setState((prev) => (prev?.key === key ? { ...next, took: prev.took } : prev));
  };
  let delay: number | undefined;
  if (refresh instanceof TimeSpan) delay = refresh.milliseconds;
  else if (state != null)
    delay = refresh?.(TimeSpan.milliseconds(state.took)).milliseconds;
  useEffect(() => {
    if (delay == null || state == null) return;
    const age = performance.now() - state.at;
    const timer = setTimeout(() => setAttempt((n) => n + 1), Math.max(0, delay - age));
    return () => clearTimeout(timer);
  }, [state, delay]);
  if (key == null || state == null) return { current: false, retry, update };
  const mine = state.key === key;
  return {
    value: state.value,
    last: state.last,
    current: mine && (state.error == null || state.value !== undefined),
    error: mine ? state.error : undefined,
    retry,
    update,
  };
};
