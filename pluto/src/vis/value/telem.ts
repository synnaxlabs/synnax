// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import {
  type Aggregation,
  type CrudeTimeSpan,
  dynamicWindow,
  type notation,
  TimeSpan,
} from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import type { sparkline } from "@/vis/sparkline/aether";

export interface NumberSourceArgs {
  channel?: channel.Key;
  rollingAverage?: number;
}

/** numberSource builds the averaged sample that a value channel shows. */
export const numberSource = ({
  channel = 0,
  rollingAverage = 1,
}: NumberSourceArgs): telem.NumberSourceSpec =>
  telem.sourcePipeline("number", {
    connections: [{ from: "valueStream", to: "rollingAverage" }],
    segments: {
      valueStream: telem.streamChannelValue({ channel }),
      rollingAverage: telem.rollingAverage({ windowSize: rollingAverage }),
    },
    outlet: "rollingAverage",
  });

export interface StringSourceArgs extends NumberSourceArgs {
  precision?: number;
  notation?: notation.Notation;
}

/** stringSource builds the formatted display pipeline for a value channel. */
export const stringSource = ({
  precision = 2,
  notation,
  ...rest
}: StringSourceArgs): telem.StringSourceSpec =>
  telem.sourcePipeline("string", {
    connections: [{ from: "number", to: "stringifier" }],
    segments: {
      number: numberSource(rest),
      stringifier: telem.stringifyNumber({ precision, notation }),
    },
    outlet: "stringifier",
  });

/** The most channels that a sparkline draws beside the channel of its value. */
export const MAX_SPARKLINE_CHANNELS = 4;

export interface SparklineSourceArgs {
  channel?: channel.Key;
  /** The channels that draw as gray lines. A channel past the fourth draws nothing. */
  others?: channel.Key[];
  /** The span of time that the lines cover. */
  timeSpan: CrudeTimeSpan;
}

/** sparklineSources builds what the sparkline of a value channel reads. */
export const sparklineSources = ({
  channel = 0,
  others = [],
  timeSpan,
}: SparklineSourceArgs): Pick<
  sparkline.State,
  "average" | "extremes" | "others" | "timeSpan"
> => {
  const span = new TimeSpan(timeSpan);
  const window = dynamicWindow(span);
  const source = (
    channel: channel.Key,
    aggregation: Aggregation,
  ): telem.SeriesSourceSpec => telem.channelPoints({ channel, window, aggregation });
  return {
    average: source(channel, "average"),
    extremes: source(channel, "min_max"),
    others: others
      .slice(0, MAX_SPARKLINE_CHANNELS)
      .map((key) => source(key, "average")),
    timeSpan: span.nanoseconds,
  };
};
