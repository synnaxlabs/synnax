// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { matrix } from "@/schematic/lens/fade";

// How far from its symbol a name or a readout can sit and still draw, in px.
const REACH = 5000;

export interface FilterProps {
  id: string;
  /** The color of the canvas under the symbols. */
  ground: color.Color;
}

/**
 * Filter defines the filter that a faded symbol draws through. It is one color matrix,
 * as WebKit draws each function of a CSS filter in its own pass on each frame of a pan.
 */
export const Filter = ({ id, ground }: FilterProps): ReactElement => (
  <svg className={CSS.BE("schematic", "lens-filter")} width={0} height={0} aria-hidden>
    <filter
      id={id}
      filterUnits="userSpaceOnUse"
      x={-REACH}
      y={-REACH}
      width={2 * REACH}
      height={2 * REACH}
      colorInterpolationFilters="sRGB"
    >
      <feColorMatrix type="matrix" values={matrix(ground).join(" ")} />
    </filter>
  </svg>
);
