// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Cell.css";

import { Menu } from "@synnaxlabs/lyra/menu";
import { border, box, color, type direction, type xy } from "@synnaxlabs/x";
import type {
  ComponentPropsWithoutRef,
  CSSProperties,
  PropsWithChildren,
  ReactElement,
} from "react";

import { CSS } from "@/css";
import { Frozen } from "@/table/frozen";
import type { Merge } from "@/table/merge";
import { transform } from "@/table/shift";
import { fade } from "@/vis/fade/aether";

export interface CellProps extends PropsWithChildren {
  cellKey: string;
  /** The stored size of the cell, from its own top left. */
  box: box.Box;
  /** Rounding of the corners in px. */
  borderRadius?: border.CrudeRadius;
  /** The color behind the content. */
  fill?: color.Color;
  /** How far the cell slides while a move previews where it lands. */
  shift: xy.XY;
  /** Where the cell stays in view, in px from the left edge of the view. */
  left?: number;
  /** Where the cell stays in view, in px from the top edge of the view. */
  top?: number;
  /** Where the content of a merged cell goes. It fills the cell without one. */
  merged?: Pick<Merge.Content, "stays" | "borderRadius"> & { area: Merge.Area };
  selected: boolean;
  /** The place of the cell in its row for a screen reader. */
  columnIndex?: number;
}

const LEVEL = Frozen.LEVEL;
const MERGED_LEFT = CSS.variable("table-merged-left");
const MERGED_TOP = CSS.variable("table-merged-top");
const MERGED_WIDTH = CSS.variable("table-merged-width");
const MERGED_HEIGHT = CSS.variable("table-merged-height");
const MERGED_CLIP = CSS.variable("table-merged-clip");
const MERGED_RADIUS = CSS.variable("table-merged-radius");

const cssRadius = (radius?: border.CrudeRadius): string | undefined => {
  if (radius == null) return undefined;
  const { topLeft, topRight, bottomRight, bottomLeft } = border.constructRadius(radius);
  return [topLeft, topRight, bottomRight, bottomLeft]
    .map(({ x }) => `${x}px`)
    .join(" ");
};

const mergedStyle = ({
  area: { x, y, width, height, cut },
  borderRadius,
}: NonNullable<CellProps["merged"]>): CSSProperties => ({
  [MERGED_LEFT]: `${x}px`,
  [MERGED_TOP]: `${y}px`,
  [MERGED_WIDTH]: `${width}px`,
  [MERGED_HEIGHT]: `${height}px`,
  [MERGED_CLIP]:
    cut.x === 0 && cut.y === 0 ? "none" : `inset(${cut.y}px 0 0 ${cut.x}px)`,
  [MERGED_RADIUS]: cssRadius(borderRadius),
});

/** Cell is the <td> that holds the {@link Content} of a variant. */
export const Cell = ({
  cellKey,
  box: b,
  borderRadius,
  fill,
  shift,
  left,
  top,
  merged,
  selected,
  columnIndex,
  children,
}: CellProps): ReactElement => {
  const stays = merged?.stays ?? { x: left != null, y: top != null };
  const isFrozen = left != null || top != null;
  const ends = (dir: direction.Direction): boolean =>
    merged?.area.isShort[dir] === true;
  // The canvas draws into the box, so the <td> takes the stored size, not the size of
  // its content: with hidden indicators, the first data row sets the width of each
  // column.
  const cellStyle = {
    borderRadius: cssRadius(borderRadius),
    backgroundColor: color.cssString(fill),
    width: box.width(b),
    height: box.height(b),
    transform: transform(shift),
    left,
    top,
    [LEVEL]: Frozen.levelOf(stays) || undefined,
    ...(merged != null && mergedStyle(merged)),
  };
  return (
    <td
      id={cellKey}
      style={cellStyle}
      aria-colindex={columnIndex}
      className={CSS.cls(
        CSS.BE("table", "cell"),
        isFrozen && CSS.BEM("table", "cell", "frozen"),
        merged != null && CSS.BEM("table", "cell", "merged"),
        ends("x") && CSS.BEM("table", "cell", "short-x"),
        ends("y") && CSS.BEM("table", "cell", "short-y"),
        CSS.selected(selected),
        Menu.CONTEXT_TARGET,
        selected && Menu.CONTEXT_SELECTED,
      )}
    >
      {children}
    </td>
  );
};

// One property, so a cell that fades starts one transition and not two.
const FADED: CSSProperties = {
  filter: `saturate(${fade.SATURATION}) opacity(${fade.STRENGTH})`,
};

export interface ContentProps extends Pick<
  ComponentPropsWithoutRef<"div">,
  "children" | "style" | "onDoubleClick"
> {
  kind: "text" | "readout" | "control";
  /** Whether the content draws weak, to leave the eye on other cells. */
  faded?: boolean;
}

/** Content is the root of what a cell variant shows. It fills the cell. */
export const Content = ({
  kind,
  faded = false,
  style,
  children,
  ...rest
}: ContentProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.BEM("table", "cell", "content"),
      CSS.BEM("table", "cell", kind),
    )}
    style={{ ...style, ...(faded && FADED) }}
    {...rest}
  >
    {children}
  </div>
);
