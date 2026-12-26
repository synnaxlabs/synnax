// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/drop/Overlay.css";

import { math } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import type { Borders } from "@/table/borders";
import { type Block, blockOf, findCellPosition, type RowLayout } from "@/table/queries";

export interface OverlayProps {
  rows: RowLayout[];
  /** The cells that take the drag. */
  targets: string[];
  rowSizes: number[];
  colSizes: number[];
  corners: Borders.Corners;
  /** How far the cells start from the corner of the table. */
  inset: number;
}

const styleOf = (
  { start, end }: Block,
  { rowSizes, colSizes }: Pick<OverlayProps, "rowSizes" | "colSizes">,
) => ({
  left: math.sum(colSizes.slice(0, start.x)),
  top: math.sum(rowSizes.slice(0, start.y)),
  width: math.sum(colSizes.slice(start.x, end.x + 1)),
  height: math.sum(rowSizes.slice(start.y, end.y + 1)),
});

/**
 * Lights the cells of a table that can take a drag, and more strongly the ones that
 * take it when it ends now: one box for a block, or one for each cell.
 */
export const Overlay = ({
  rows,
  targets,
  rowSizes,
  colSizes,
  corners: { topLeft, topRight, bottomRight, bottomLeft },
  inset,
}: OverlayProps): ReactElement => {
  const block = blockOf(rows, targets);
  const boxes =
    block != null
      ? [block]
      : targets.flatMap((key) => {
          const at = findCellPosition(rows, key);
          return at == null ? [] : [{ start: at, end: at }];
        });
  const style = {
    left: inset,
    top: inset,
    width: math.sum(colSizes),
    height: math.sum(rowSizes),
    borderRadius: `${topLeft}px ${topRight}px ${bottomRight}px ${bottomLeft}px`,
  };
  return (
    <div className={CSS.B("table-drop")} style={style} aria-hidden>
      {boxes.map((b) => (
        <div
          key={`${b.start.x}-${b.start.y}`}
          className={CSS.BE("table-drop", "target")}
          style={styleOf(b, { rowSizes, colSizes })}
        />
      ))}
    </div>
  );
};
