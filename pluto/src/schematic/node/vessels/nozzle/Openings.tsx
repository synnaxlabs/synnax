// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/vessels/nozzle/nozzle.css";

import { type ReactElement, type ReactNode, useId } from "react";

import { CSS } from "@/css";
import { Part } from "@/schematic/node/common/part";
import type { Opening } from "@/schematic/node/vessels/nozzle/nozzle";

/** FAR reaches past any vessel, so a mask or a clip from it holds the whole drawing. */
const FAR = 1e5;
const EVERYWHERE = `M${-FAR},${-FAR}H${FAR}V${FAR}H${-FAR}Z`;

/** PAINTS are the classes that fill the rings and the seams of the flanges. */
const PAINTS = {
  ring: CSS.BE("nozzle", "ring"),
  ground: CSS.BE("nozzle", "ground"),
} as const;

export interface OpeningsProps {
  openings: Opening[];
  /** fill is the vessel's fill, drawn over the ground in each cover. */
  fill?: string;
  /** strokeWidth is the width of the vessel's wall, in screen pixels. */
  strokeWidth: number;
  /** contents is the outline of what the vessel holds, as SVG path data. The covers
   * paint only outside it, so a level drawn under the vessel shows in each opening. */
  contents?: string;
  /** children is the vessel's wall, which each opening cuts. */
  children?: ReactNode;
}

/**
 * Openings draws where pipes enter a vessel: its wall cut open across each pipe, then
 * the covers in the ground and the vessel's fill, then the fillets in the vessel's
 * color. A blind nozzle's stub fills and strokes the same way, under its flange.
 */
export const Openings = ({
  openings,
  fill,
  strokeWidth,
  contents,
  children,
}: OpeningsProps): ReactElement => {
  const id = useId().replaceAll(":", "");
  const covers = Part.join(
    openings.flatMap(({ covers }) => covers.map((c) => ({ paint: "cover", ...c }))),
  );
  const stubs = openings.flatMap(({ stub }) => (stub == null ? [] : [stub.bore]));
  if (covers.length === 0) return <>{children}</>;
  const paths = covers.map(({ d }, i) => <path key={i} d={d} />);
  const flanges = Part.join(
    openings.flatMap(({ flange }): Array<Part.Piece<keyof typeof PAINTS>> =>
      flange == null
        ? []
        : [
            { paint: "ring", ...flange.rings },
            { paint: "ground", ...flange.seam },
          ],
    ),
  );
  const [cut, outside] = [`${id}-cut`, `${id}-outside`];
  return (
    <>
      <defs>
        {children != null && (
          // A mask's shapes take the stroke of the symbol around it, and a light stroke
          // in a mask shows the wall along the edge of each cut.
          <mask
            id={cut}
            maskUnits="userSpaceOnUse"
            x={-FAR}
            y={-FAR}
            width={2 * FAR}
            height={2 * FAR}
            stroke="none"
          >
            <path d={EVERYWHERE} fill="white" />
            <g fill="black">{paths}</g>
          </mask>
        )}
        {contents != null && (
          <clipPath id={outside}>
            <path d={EVERYWHERE + contents} clipRule="evenodd" />
          </clipPath>
        )}
      </defs>
      {children != null && <g mask={`url(#${cut})`}>{children}</g>}
      <g className={CSS.B("nozzle")}>
        <g clipPath={contents == null ? undefined : `url(#${outside})`}>
          <g className={CSS.BE("nozzle", "ground")}>{paths}</g>
          {fill != null && (
            <g className={CSS.BE("nozzle", "tint")} fill={fill}>
              {paths}
            </g>
          )}
        </g>
        <path
          className={CSS.BE("nozzle", "fillets")}
          d={openings.map(({ fillets }) => fillets).join("")}
          strokeWidth={strokeWidth}
          vectorEffect="non-scaling-stroke"
        />
        {stubs.length > 0 && (
          <>
            <path className={CSS.BE("nozzle", "ground")} d={stubs.join("")} />
            {fill != null && (
              <path
                className={CSS.BE("nozzle", "tint")}
                d={stubs.join("")}
                fill={fill}
              />
            )}
            <path
              className={CSS.BE("nozzle", "fillets")}
              d={openings.map(({ stub }) => stub?.walls ?? "").join("")}
              strokeWidth={strokeWidth}
              vectorEffect="non-scaling-stroke"
            />
          </>
        )}
        {flanges.map(({ paint, d }, i) => (
          <path key={i} className={PAINTS[paint]} d={d} />
        ))}
      </g>
    </>
  );
};
