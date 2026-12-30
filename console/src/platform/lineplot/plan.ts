// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";

import { ChannelView } from "@/platform/channel-view";

/** One plot with more lines than this is slow to read and to draw. */
export const MAX_LINES = 100;
/** Says why a plot refuses more channels than {@link MAX_LINES}. */
export const TOO_MANY = `One plot shows up to ${MAX_LINES} channels`;

/** A new line plot of a set of channels. */
export interface Plan extends ChannelView.InOneProject {
  /** The channels that open in a plot by default. */
  plotted: channel.Key[];
}

/**
 * Plans one new line plot of the channels. The plan leaves out the channels that a plot
 * does not show, such as timestamps, and its refusal says why no plot can open.
 */
export const plan = (
  channels: Pick<
    channel.Payload,
    "key" | "project" | "virtual" | "calculated" | "dataType"
  >[],
): Plan => {
  const plotted = channels
    .filter((ch) => ChannelView.of(ch) === "plot")
    .map(({ key }) => key);
  const { project, refusal } = ChannelView.inOneProject(channels);
  const tooMany = plotted.length > MAX_LINES ? TOO_MANY : undefined;
  return { plotted, project, refusal: refusal ?? tooMany };
};
