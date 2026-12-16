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

import { type Case, isLive } from "./cases";

// The page and the worker share these values, and the driver reads the page through the
// Bench object on the window. Both arms of a comparison load this file from the head,
// so it may use only APIs that every compared build has.

const START = TimeStamp.seconds(1_750_000_000);
/** The data of a plot that is not live: a week of samples. */
export const WEEK = new TimeRange(START, START.add(TimeSpan.days(7)));
/** The span of a live plot. */
export const LIVE_SPAN = TimeSpan.minutes(10);
/** How often a live case writes the samples of the time that passed. */
export const TICK = TimeSpan.milliseconds(16);
/** The rate of every channel, in Hz. */
const RATE = 1000;
/** The size of the canvas that every case draws in, as in the Node bench. */
export const CANVAS = box.construct(0, 0, 1000, 500);

/** The number of values that the schematic case shows. One of them changes. */
export const VALUES = 100;
export const VALUE_COLUMNS = 10;
export const TABLE_ROWS = 10;
export const TABLE_COLUMNS = 5;
/** The number of live plots that the contend case shows. The first has a tooltip. */
export const CONTEND_PLOTS = 8;
export const CONTEND_COLUMNS = 4;
/** The number of lines of each plot of the contend case. */
export const CONTEND_LINES = 10;

/** The name of the BroadcastChannel that the worker sends its renderer on. */
export const BROADCAST = "pluto-bench";

const channelCount = ({ name, lines }: Case): number => {
  if (name === "values" || name === "log") return 1;
  if (name === "table") return TABLE_ROWS * TABLE_COLUMNS;
  if (name === "contend") return CONTEND_PLOTS * CONTEND_LINES;
  return lines;
};

/** @returns the props of the synthetic Core that serves the case. */
export const coreProps = (c: Case): SyntheticCoreProps => ({
  rate: RATE,
  start: START,
  now: isLive(c) ? START.add(TimeSpan.hours(1)) : WEEK.end,
  channels: channelCount(c),
});

/** What the worker reads from the WebGL2 context of Pluto's canvas once it has one. */
export interface RendererInfo {
  type: "renderer";
  /** The unmasked renderer string, or "none" when the canvas has no WebGL2 context. */
  renderer: string;
  /** True when the canvas's context has the GPU timer extension. */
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
