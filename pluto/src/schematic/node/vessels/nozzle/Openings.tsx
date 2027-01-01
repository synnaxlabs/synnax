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
import { Cut, EVERYWHERE } from "@/schematic/node/vessels/nozzle/Cut";
import type { Opening } from "@/schematic/node/vessels/nozzle/nozzle";

/** PAINTS are the classes that fill the rings and the seams of the flanges. */
const PAINTS = {
  ring: CSS.BE("nozzle", "ring"),
  ground: CSS.BE("nozzle", "ground"),
} as const;

export interface OpeningsProps {
  openings: Opening[];
  live?: boolean;
  /** body paints a vessel and its necks in one pass above the pipe ends. */
  body?: ReactNode;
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
 * Openings covers the pipe ends, draws the vessel with its wall cut open across each
 * pipe, then draws the fillets, necks and flanges.
 */
export const Openings = ({
  openings,
  live = false,
  body,
  fill,
  strokeWidth,
  contents,
  children,
}: OpeningsProps): ReactElement => {
  const outside = `${useId().replaceAll(":", "")}-outside`;
  const covers = Part.join(
    openings.flatMap(({ covers }) => covers.map((c) => ({ paint: "cover", ...c }))),
  );
  const necks = openings.map(({ necks }) => necks).join("");
  if (covers.length === 0)
    return (
      <>
        {body}
        {children}
      </>
    );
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
  return (
    <>
      {!live && contents != null && (
        <defs>
          <clipPath id={outside}>
            <path d={EVERYWHERE + contents} clipRule="evenodd" />
          </clipPath>
        </defs>
      )}
      {!live && (
        <g clipPath={contents == null ? undefined : `url(#${outside})`}>
          <g className={CSS.BE("nozzle", "ground")}>{paths}</g>
          {fill != null && (
            <g className={CSS.BE("nozzle", "tint")} fill={fill}>
              {paths}
            </g>
          )}
        </g>
      )}
      {body}
      {children != null && <Cut paths={covers.map(({ d }) => d)}>{children}</Cut>}
      <g className={CSS.B("nozzle")}>
        <path
          className={CSS.BE("nozzle", "fillets")}
          d={openings.map(({ fillets }) => fillets).join("")}
          strokeWidth={strokeWidth}
          vectorEffect="non-scaling-stroke"
        />
        {necks !== "" && (
          <path
            className={CSS.BE("nozzle", "neck")}
            d={necks}
            strokeWidth={strokeWidth}
            vectorEffect="non-scaling-stroke"
          />
        )}
        {flanges.map(({ paint, d }, i) => (
          <path key={i} className={PAINTS[paint]} d={d} />
        ))}
      </g>
    </>
  );
};
