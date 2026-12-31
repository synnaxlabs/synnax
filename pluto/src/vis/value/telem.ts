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
  TimeSpan,
} from "@synnaxlabs/x";

import { telem } from "@/telem/aether";
import type { sparkline } from "@/vis/sparkline/aether";

/** The most channels that a sparkline draws beside the channel of its value. */
export const MAX_SPARKLINE_CHANNELS = 4;

export interface SparklineSourceArgs {
  channel?: channel.Key;
  /** The channels that draw as gray lines. A channel past the fourth draws nothing. */
  others?: channel.Key[];
  /** The span of time that the lines cover. */
  timeSpan: CrudeTimeSpan;
  /**
   * The unit that the lines draw in. A channel that has no unit draws its own numbers,
   * and one whose unit does not convert draws nothing.
   */
  units?: string;
}

/** sparklineSources builds what the sparkline of a value channel reads. */
export const sparklineSources = ({
  channel = 0,
  others = [],
  timeSpan,
  units,
}: SparklineSourceArgs): Pick<
  sparkline.State,
  "average" | "extremes" | "others" | "timeSpan"
> => {
  const span = new TimeSpan(timeSpan);
  const window = dynamicWindow(span);
  const source = (
    channel: channel.Key,
    aggregation: Aggregation,
  ): telem.SeriesSourceSpec =>
    telem.channelPoints({ channel, window, aggregation, units });
  return {
    average: source(channel, "average"),
    extremes: source(channel, "min_max"),
    others: others
      .slice(0, MAX_SPARKLINE_CHANNELS)
      .map((key) => source(key, "average")),
    timeSpan: span.nanoseconds,
  };
};
