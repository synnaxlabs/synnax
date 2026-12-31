// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Theming } from "@synnaxlabs/lyra/theming";
import { color } from "@synnaxlabs/x";
import { type CSSProperties, type ReactElement, useId } from "react";

import { CSS } from "@/css";
import { matrix } from "@/schematic/lens/fade";
import { fade } from "@/vis/fade/aether";

const FILTER = CSS.variable("lens-filter");
const INVERT = CSS.variable("lens-invert");
const SATURATION = CSS.variable("lens-saturation");
const STRENGTH = CSS.variable("lens-strength");

// How far from its symbol a name or a readout can sit and still draw, in px.
const REACH = 5000;

interface FilterProps {
  id: string;
  /** The color of the canvas under the symbols. */
  ground: color.Color;
}

/**
 * Filter defines the filter that a faded symbol draws through. It is one color matrix,
 * as WebKit draws each function of a CSS filter in its own pass on each frame of a pan.
 */
const Filter = ({ id, ground }: FilterProps): ReactElement => (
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

export interface UseFilterReturn {
  /** style gives the canvas the values that a faded symbol draws with. */
  style: CSSProperties;
  /** filter is the filter itself, to render inside the canvas. */
  filter: ReactElement;
}

/** useFilter gives a canvas the look of its faded symbols in the current theme. */
export const useFilter = (): UseFilterReturn => {
  const ground = Theming.use().colors.gray.l0;
  // WebKit keeps the last drawing of a symbol when only the content of its filter
  // changes, so each ground gets its own id.
  const id = `${useId()}${color.hex(ground).slice(1)}`;
  return {
    style: {
      [FILTER]: `url(#${id})`,
      [INVERT]: color.isLight(ground) ? 1 : 0,
      [SATURATION]: fade.SATURATION,
      [STRENGTH]: fade.STRENGTH,
    },
    filter: <Filter id={id} ground={ground} />,
  };
};
