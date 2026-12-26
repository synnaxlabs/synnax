// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/preview/Cells.css";

import { Text } from "@synnaxlabs/lyra/text";
import { math, type xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";

/** Something that a cell will hold. */
export interface Label {
  text: string;
  /** Whether the text tells why the cell stays empty. */
  empty?: boolean;
}

export interface CellsProps {
  /** The cells that change, by their place in the table. */
  cells: (xy.XY & { labels: Label[] })[];
  rowSizes: number[];
  colSizes: number[];
  /** Where the cells start in the space that holds the table. */
  origin: xy.XY;
}

/** Draws cells as they will be, over the table as it is. */
export const Cells = ({
  cells,
  rowSizes,
  colSizes,
  origin,
}: CellsProps): ReactElement => (
  <div className={CSS.B("table-preview")} style={{ left: origin.x, top: origin.y }}>
    {cells.map(({ x, y, labels }) => (
      <div
        key={`${x}-${y}`}
        className={CSS.BE("table-preview", "cell")}
        style={{
          left: math.sum(colSizes.slice(0, x)),
          top: math.sum(rowSizes.slice(0, y)),
          width: colSizes[x],
          height: rowSizes[y],
        }}
      >
        {labels.map(({ text, empty = false }, i) => (
          <Text.Text
            key={i}
            level="small"
            color={empty ? undefined : 10}
            status={empty ? "warning" : undefined}
            overflow="fade"
          >
            {text}
          </Text.Text>
        ))}
      </div>
    ))}
  </div>
);
