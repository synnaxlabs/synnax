// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import { NODE_RX, type NodeColors } from "@/components/stream/diagrams/theme";
import type { Direction } from "@/components/stream/diagrams/types";

export const TAB_EXTEND = 10;
export const MINI_TAB_EXTEND = 6;

const TRANSITION = "fill 0.3s ease, stroke 0.3s ease";

interface TabProps {
  /** The center of the edge of the node that the tab sits on. */
  x: number;
  y: number;
  /** Whether the flow enters or leaves the node at the tab. */
  side: "start" | "end";
  direction: Direction;
  colors: NodeColors;
}

interface Geometry {
  extend: number;
  overlap: number;
  /** The gap between the outer and the inner rectangle. */
  inset: number;
  outer: { height: number; rx: number };
  inner: { height: number; rx: number };
}

const TAB: Geometry = {
  extend: TAB_EXTEND,
  overlap: 14,
  inset: 3,
  outer: { height: 18, rx: NODE_RX },
  inner: { height: 10, rx: 2 },
};

const MINI_TAB: Geometry = {
  extend: MINI_TAB_EXTEND,
  overlap: 8,
  inset: 2,
  outer: { height: 12, rx: 3 },
  inner: { height: 6, rx: 1.5 },
};

const draw = (
  { extend, overlap, inset, outer, inner }: Geometry,
  { x, y, side, direction, colors }: TabProps,
): ReactElement => {
  const left = side === "end" ? x - overlap : x - extend;
  return (
    <g transform={direction === "down" ? `rotate(90 ${x} ${y})` : undefined}>
      <rect
        x={left}
        y={y - outer.height / 2}
        width={extend + overlap}
        height={outer.height}
        rx={outer.rx}
        fill={colors.tabFill}
        stroke={colors.tabBorder}
        strokeWidth={0.5}
        style={{ transition: TRANSITION }}
      />
      <rect
        x={left + inset}
        y={y - inner.height / 2}
        width={extend + overlap - 2 * inset}
        height={inner.height}
        rx={inner.rx}
        fill={colors.tabCenter}
        style={{ transition: TRANSITION }}
      />
    </g>
  );
};

export const Tab = (props: TabProps): ReactElement => draw(TAB, props);

export const MiniTab = (props: TabProps): ReactElement => draw(MINI_TAB, props);
