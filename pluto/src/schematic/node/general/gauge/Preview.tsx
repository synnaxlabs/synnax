// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Color } from "@/color";

const WIDTH = 67;
const RADIUS = 28;
const TRACK = 5;
const VALUE = 2 / 3;

const SWEEPS: Record<schematic.GaugeShape, number> = {
  half: 180,
  two_thirds: 240,
  three_quarters: 270,
};

/** Preview draws a gauge with an example value. */
export const Preview = ({
  shape,
  barColor,
}: schematic.GaugeNodeConfig): ReactElement => {
  const [fill] = Color.useValues([barColor]);
  const sweep = SWEEPS[shape];
  const center = WIDTH / 2;
  const ring = {
    cx: center,
    cy: center,
    r: RADIUS,
    fill: "none",
    strokeWidth: TRACK,
    pathLength: 360,
    // The ring is open at the bottom.
    transform: `rotate(${90 + (360 - sweep) / 2} ${center} ${center})`,
  };
  // The view box lets a host that bounds the svg, such as a thumbnail, scale it down.
  return (
    <svg width={WIDTH} height={WIDTH} viewBox={`0 0 ${WIDTH} ${WIDTH}`}>
      <circle
        {...ring}
        stroke="var(--pluto-gray-l4)"
        strokeDasharray={`${sweep} 360`}
      />
      <circle
        {...ring}
        stroke={fill == null ? "var(--pluto-gray-l9)" : color.rgbaString(fill)}
        strokeDasharray={`${sweep * VALUE} 360`}
      />
      <text
        x={center}
        y={center}
        fill="var(--pluto-gray-l11)"
        fontSize={16}
        fontWeight={500}
        textAnchor="middle"
        dominantBaseline="central"
      >
        750
      </text>
    </svg>
  );
};
