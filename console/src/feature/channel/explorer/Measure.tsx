// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/explorer/Measure.css";

import { Text } from "@synnaxlabs/lyra/text";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/platform/css";
import { SavedData } from "@/platform/saved-data";

const B = "channel-measure";

export interface SizeProps {
  /** Absent for what saves nothing, whose place stays empty. */
  size?: number;
  weight?: Text.TextProps["weight"];
}

/** The size of saved data, in the last column of the explorer. */
export const Size = ({ size, weight }: SizeProps): ReactElement => (
  <Text.Text
    el="span"
    level="small"
    weight={weight}
    color={size === 0 ? 7 : 10}
    className={CSS.BE(B, "size")}
  >
    {size == null ? "" : size === 0 ? "No data" : SavedData.nameSize(size)}
  </Text.Text>
);

export interface MeasureProps extends Pick<SizeProps, "size"> {
  /** The size that fills the bar. */
  most: number;
}

/** Sets the share of its width that a bar fills. */
const filled = (share: number): CSSProperties =>
  ({ "--console-channel-measure": `${share * 100}%` }) as CSSProperties;

/** The size of the saved data of a channel, with a bar against the largest one. */
export const Measure = ({ size, most }: MeasureProps): ReactElement => (
  <span className={CSS.B(B)}>
    {size != null && size > 0 && (
      <span className={CSS.BE(B, "bar")} style={filled(size / most)} />
    )}
    <Size size={size} />
  </span>
);
