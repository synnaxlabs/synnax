// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, color, lineplot } from "@synnaxlabs/client";
import { useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import type { color as xcolor } from "@synnaxlabs/x";
import { useEffect } from "react";

import { useContext } from "@/lineplot/Frame";
import { Line as Base } from "@/vis/line";
import { line } from "@/vis/line/aether";
import { Problem } from "@/vis/problem";

export interface LineProps extends Base.UseProps {
  legendGroup: string;
  /** Whether the line has a legend entry. A line drawn as several traces lists one. */
  legend?: boolean;
  /** The y axis of the line, for its legend entry. */
  axis?: lineplot.AxisKey;
  /** The stored color of the line, for its legend entry. */
  pickedColor?: color.Ref;
  /** The color that the theme picks for the line, for its legend entry. */
  autoColor?: xcolor.Crude;
  /** The channel of the x axis. Undefined when x is the time of the y channel. */
  xChannel?: channel.Key;
  yChannel?: channel.Key;
  /** Entries with one problem group count as one line that lost data. */
  problemGroup?: string;
}

export const Line = ({
  aetherKey,
  color,
  pickedColor,
  autoColor,
  label = "",
  legendGroup,
  visible = true,
  legend = true,
  axis,
  xChannel,
  yChannel,
  problemGroup,
  ...rest
}: LineProps): null => {
  const cKey = useUniqueKey(aetherKey);
  const { setLine, removeLine } = useContext("Line");
  useEffect(() => {
    if (!legend) return;
    setLine({
      key: cKey,
      color,
      pickedColor,
      autoColor,
      label,
      visible,
      legendGroup,
      axis,
    });
    return () => removeLine(cKey);
  }, [label, color, pickedColor, autoColor, visible, legendGroup, legend, axis]);
  const reported = Base.use({ aetherKey: cKey, color, label, visible, ...rest });
  const lost = legend ? reported : line.NOT_LOST;
  const lostBy = (loss: Base.Loss): channel.Key[] => [
    ...(lost.x === loss && xChannel != null ? [xChannel] : []),
    ...(lost.y === loss && yChannel != null ? [yChannel] : []),
  ];
  const missing = Problem.useMissing(lostBy("missing"));
  const report = useMemoDeepEqual<Problem.Report>({
    name: label,
    stale: lostBy("stale"),
    missing,
    unmatched: [],
    unreadable: lostBy("unreadable"),
    deleted: lost.x === "deleted" || lost.y === "deleted",
    group: problemGroup,
  });
  Problem.useReport(cKey, Problem.isShown(report) || report.deleted ? report : null);
  return null;
};
