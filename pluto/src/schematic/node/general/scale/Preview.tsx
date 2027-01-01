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

const WIDTH = 30;
const HEIGHT = 48;
const BAR = { x: 8, width: 8, rx: 3 };
const TOP = 3;
const BOTTOM = 45;
const TICK_START = 19;
const TICK_END = 23;
const TICKS = [TOP, (TOP + BOTTOM) / 2, BOTTOM];
const VALUE_Y = 15;

/** Preview draws a scale with an example value. */
export const Preview = ({
  barColor,
  scaleHidden,
}: schematic.ScaleNodeConfig): ReactElement => {
  const [fill] = Color.useValues([barColor]);
  // The view box lets a host that bounds the svg, such as a thumbnail, scale it down.
  return (
    <svg width={WIDTH} height={HEIGHT} viewBox={`0 0 ${WIDTH} ${HEIGHT}`}>
      <rect {...BAR} y={TOP} height={BOTTOM - TOP} fill="var(--pluto-gray-l4)" />
      <rect
        {...BAR}
        y={VALUE_Y}
        height={BOTTOM - VALUE_Y}
        fill={fill == null ? "var(--pluto-gray-l9)" : color.rgbaString(fill)}
      />
      {!scaleHidden &&
        TICKS.map((y) => (
          <line
            key={y}
            x1={TICK_START}
            y1={y}
            x2={TICK_END}
            y2={y}
            stroke="var(--pluto-gray-l8)"
            strokeWidth={1}
          />
        ))}
    </svg>
  );
};
