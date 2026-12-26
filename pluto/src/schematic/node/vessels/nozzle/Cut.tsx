// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type PropsWithChildren, type ReactElement, useId } from "react";

/** FAR reaches past any vessel, so a mask or a clip from it holds the whole drawing. */
const FAR = 1e5;

/** EVERYWHERE is the outline of the whole drawing, as SVG path data. */
export const EVERYWHERE = `M${-FAR},${-FAR}H${FAR}V${FAR}H${-FAR}Z`;

export interface CutProps extends PropsWithChildren {
  /** paths are the shapes to cut away, as SVG path data. */
  paths: string[];
}

/** Cut draws its children outside every path. */
export const Cut = ({ paths, children }: CutProps): ReactElement => {
  const id = useId().replaceAll(":", "");
  return (
    <>
      <defs>
        {/* A mask's shapes take the stroke of the symbol around it, and a light stroke
            in a mask shows the children along the edge of each cut. */}
        <mask
          id={id}
          maskUnits="userSpaceOnUse"
          x={-FAR}
          y={-FAR}
          width={2 * FAR}
          height={2 * FAR}
          stroke="none"
        >
          <path d={EVERYWHERE} fill="white" />
          {paths.map((d, i) => (
            <path key={i} d={d} fill="black" />
          ))}
        </mask>
      </defs>
      <g mask={`url(#${id})`}>{children}</g>
    </>
  );
};
