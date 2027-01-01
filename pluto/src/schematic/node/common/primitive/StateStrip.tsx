// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/primitive/StateStrip.css";

import { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { SYMBOL_COLOR } from "@/schematic/node/common/primitive/variables";

const STATE = CSS.variable("symbol-state");

/** The CSS variable of the height of a strip and the line above it. */
export const STRIP_HEIGHT = CSS.variable("symbol-strip-height");

/**
 * The class of a symbol with a strip. Its side points stay level with what is above the
 * strip, so a strip never bends a line.
 */
export const STRIPPED_CLASS = CSS.BM("symbol", "stripped");

export interface StateStripProps {
  /** The color of the state. A state with no color leaves the strip empty. */
  value?: color.Crude;
}

/** StateStrip fills a strip with the color of the state that a device reports. */
export const StateStrip = ({ value }: StateStripProps): ReactElement => (
  <div
    className={CSS.BE("symbol-strip", "state")}
    style={{ [STATE]: color.hex(value) }}
  />
);

export interface ControlStripProps extends StateStripProps {
  /** The color of the control above, which the border takes. It is gray without one. */
  strokeColor?: color.Crude;
  className?: string;
}

/** ControlStrip is the strip of a {@link StateStrip} that closes a control. */
export const ControlStrip = ({
  strokeColor,
  value,
  className,
}: ControlStripProps): ReactElement => {
  const symbolColor = color.rgbaString(strokeColor);
  return (
    <div
      className={CSS.cls(
        CSS.B("symbol-strip"),
        CSS.symbolColored,
        symbolColor != null && CSS.M("colored"),
        className,
      )}
      style={{ [SYMBOL_COLOR]: symbolColor }}
    >
      <StateStrip value={value} />
    </div>
  );
};
