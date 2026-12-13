// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/nozzle/nozzle.css";

import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Opening } from "@/schematic/node/vessels/nozzle/nozzle";

export interface OpeningsProps {
  openings: Opening[];
  /** fill is the vessel's fill, drawn over the ground in each cover. */
  fill?: string;
  /** strokeWidth is the width of the vessel's wall, in screen pixels. */
  strokeWidth: number;
}

/**
 * Openings draws where pipes enter a vessel, over its wall: the covers in the ground
 * and the vessel's fill, then the fillets in the vessel's color.
 */
export const Openings = ({
  openings,
  fill,
  strokeWidth,
}: OpeningsProps): ReactElement | null => {
  const covers = openings.flatMap(({ covers }) => covers);
  if (covers.length === 0) return null;
  const paths = covers.map((d) => <path key={d} d={d} />);
  return (
    <g className={CSS.B("nozzle")}>
      <g className={CSS.BE("nozzle", "ground")}>{paths}</g>
      {fill != null && (
        <g className={CSS.BE("nozzle", "tint")} fill={fill}>
          {paths}
        </g>
      )}
      <path
        className={CSS.BE("nozzle", "fillets")}
        d={openings.map(({ fillets }) => fillets).join("")}
        strokeWidth={strokeWidth}
        vectorEffect="non-scaling-stroke"
      />
      {openings.map(({ flange }) =>
        flange == null ? null : (
          <g key={flange.transform} transform={flange.transform}>
            {flange.rings.map((d) => (
              <path key={d} className={CSS.BE("nozzle", "ring")} d={d} />
            ))}
            <path className={CSS.BE("nozzle", "ground")} d={flange.seam} />
          </g>
        ),
      )}
    </g>
  );
};
