// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { SyntheticCoreProps } from "@synnaxlabs/client/testutil/core";
import { box, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";

import type { render } from "@/vis/render";

// The page and the worker read the case from the page's query, and the driver reads the
// page through the Bench object on the window. Both arms of a comparison load this file
// from the head, so it may use only APIs that every compared build has.

export const START = TimeStamp.seconds(1_750_000_000);
/** The data of a static plot: a week of samples. */
export const WEEK = new TimeRange(START, START.add(TimeSpan.days(7)));
/** The span of a live plot. */
export const LIVE_SPAN = TimeSpan.minutes(10);
/** How often a live case writes the samples of the time that passed. */
export const TICK = TimeSpan.milliseconds(16);
/** The rate of every channel, in Hz. */
export const RATE = 1000;
/** The size of the canvas that every case draws in, as in the Node bench. */
export const CANVAS = box.construct(0, 0, 1000, 500);

/** The number of values that the schematic case shows. One of them changes. */
export const VALUES = 100;
export const VALUE_COLUMNS = 10;
export const TABLE_ROWS = 10;
export const TABLE_COLUMNS = 5;

/** The name of the channel that the worker sends its renderer on. */
export const CHANNEL = "pluto-bench";

export const CASE_NAMES = ["static", "live", "hover", "pan", "values", "table"] as const;
export type CaseName = (typeof CASE_NAMES)[number];

/** The cases that draw a plot, at each count of lines. */
export const PLOT_CASES: CaseName[] = ["static", "live", "hover", "pan"];
export const LINE_COUNTS = [1, 10, 50];

export interface Case {
  name: CaseName;
  /** The number of lines of a plot case. One for other cases. */
  lines: number;
}

const isCaseName = (name: string | null): name is CaseName =>
  CASE_NAMES.some((n) => n === name);

/**
 * @returns the case in a page query, such as "?case=live&lines=10".
 * @throws {Error} if the query names no case.
 */
export const parseCase = (search: string): Case => {
  const params = new URLSearchParams(search);
  const name = params.get("case");
  if (!isCaseName(name)) throw new Error(`no bench case named ${name}`);
  return { name, lines: Number(params.get("lines") ?? 1) };
};

/** @returns the query of the page that runs the case. */
export const queryOf = ({ name, lines }: Case): string => `?case=${name}&lines=${lines}`;

/** @returns a name of the case for reports. */
export const caseLabel = ({ name, lines }: Case): string =>
  PLOT_CASES.includes(name) ? `${name} ${lines} lines` : name;

/** @returns true when the case writes new samples on each tick. */
export const isLive = ({ name }: Case): boolean =>
  name === "live" || name === "values" || name === "table";

const channelCount = ({ name, lines }: Case): number => {
  if (name === "values") return 1;
  if (name === "table") return TABLE_ROWS * TABLE_COLUMNS;
  return lines;
};

/** @returns the props of the synthetic Core that serves the case. */
export const coreProps = (c: Case): SyntheticCoreProps => ({
  rate: RATE,
  start: START,
  now: isLive(c) ? START.add(TimeSpan.hours(1)) : WEEK.end,
  channels: channelCount(c),
});

/** What the worker reads from its own WebGL2 context at start. */
export interface RendererInfo {
  type: "renderer";
  /** The unmasked renderer string, or "none" when the worker has no WebGL2. */
  renderer: string;
  /** True when the worker's context has the GPU timer extension. */
  timer: boolean;
  /** The worker's time origin, so the driver can put its frames on the page's clock. */
  origin: number;
}

/** What the page exposes to the driver as window.bench. */
export interface Bench {
  /** True once render stats are on and the case is mounted. */
  ready: boolean;
  renderer: RendererInfo | null;
  /** Reads the render stats, and clears them after the read when reset is true. */
  stats: (reset: boolean) => Promise<render.StatsReport | null>;
  /** The number of messages that the page posted to workers. */
  messages: number;
  /** The times of the pointer moves on the page, on the time origin clock. */
  moves: number[];
  /** The page's time origin. */
  origin: number;
}
