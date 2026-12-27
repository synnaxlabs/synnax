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

export const TAB_EXTEND = 10;
export const MINI_TAB_EXTEND = 6;

const TRANSITION = "fill 0.3s ease, stroke 0.3s ease";

interface TabProps {
  nodeEdgeX: number;
  centerY: number;
  side: "left" | "right";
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
  { nodeEdgeX, centerY, side, colors }: TabProps,
): ReactElement => {
  const x = side === "right" ? nodeEdgeX - overlap : nodeEdgeX - extend;
  return (
    <g>
      <rect
        x={x}
        y={centerY - outer.height / 2}
        width={extend + overlap}
        height={outer.height}
        rx={outer.rx}
        fill={colors.tabFill}
        stroke={colors.tabBorder}
        strokeWidth={0.5}
        style={{ transition: TRANSITION }}
      />
      <rect
        x={x + inset}
        y={centerY - inner.height / 2}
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
