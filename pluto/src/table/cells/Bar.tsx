// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Bar.css";

import { color } from "@synnaxlabs/x";
import type { ComponentPropsWithoutRef, CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";
import { staleness } from "@/vis/staleness/aether";

const STATE = CSS.variable("table-state");

/** The height of the bar of a cell, in px. */
export const BAR_HEIGHT = 3;
export const BAR_RADIUS = BAR_HEIGHT / 2;

export interface BarProps extends ComponentPropsWithoutRef<"div"> {}

/** Bar is a slim track at the bottom of a cell. Its host places it. */
export const Bar = ({ className, style, ...rest }: BarProps): ReactElement => {
  const sized: CSSProperties = {
    height: BAR_HEIGHT,
    borderRadius: BAR_RADIUS,
    ...style,
  };
  return (
    <div
      {...rest}
      className={CSS.cls(CSS.BE("table", "bar"), className)}
      style={sized}
    />
  );
};

export interface StateFillProps {
  /** The color of the state. A state with no color leaves the bar empty. */
  value?: color.Crude;
  stale: boolean;
}

/** StateFill fills a {@link Bar} with the color of the state that a device reports. */
export const StateFill = ({ value, stale }: StateFillProps): ReactElement => {
  const style: CSSProperties = {
    [STATE]: color.hex(value),
    opacity: stale ? staleness.OPACITY : undefined,
  };
  return <div className={CSS.BE("table", "state")} style={style} />;
};
