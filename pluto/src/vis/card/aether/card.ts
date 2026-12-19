// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { theme } from "@synnaxlabs/lyra/theme";
import { box, location, xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";

/** Draws an empty card that fills region. */
export const draw = (canvas: draw2d.Canvas, t: theme.Theme, region: box.Box): void =>
  canvas.box({
    region,
    fill: t.colors.gray.l1,
    stroke: t.colors.border,
    radius: Math.round(t.sizes.border.radius.small * t.sizes.base),
  });

export interface ListProps {
  /** The number of items. */
  length: number;
  /** The point the card hangs from, such as the cursor. */
  position: xy.XY;
  itemHeight: number;
  /** The gap between items. */
  spacing?: number;
  /** The width of each item. */
  width: number;
  /** Draws the item at index inside its box. */
  draw: (index: number, box: box.Box) => void;
  /** The corner of position that the card opens toward. */
  root?: location.Corner;
  /** The gap between position and the card. */
  offset?: xy.XY;
  /** The gap between the card's edge and its items. */
  padding?: xy.XY;
  /** The box the card stays inside. A card taller than it starts at its top. */
  bound?: box.Box;
}

/**
 * Draws a card of items next to a position: a filled, bordered box, then each item in
 * a box of its own, from the top.
 */
export const list = (
  canvas: draw2d.Canvas,
  t: theme.Theme,
  {
    length,
    itemHeight,
    width,
    spacing = 0,
    position,
    draw: drawItem,
    root = location.TOP_LEFT,
    offset = xy.ZERO,
    padding = xy.ZERO,
    bound,
  }: ListProps,
): void => {
  const height = length * itemHeight + padding.y * 2 + spacing * (length - 1);
  const outerWidth = width + padding.x * 2;
  const pos = { ...position };
  if (root.x === "right") pos.x -= width + offset.x * 2;
  else pos.x += offset.x;
  if (root.y === "top") pos.y -= height + offset.y * 2;
  else pos.y += offset.y;
  if (bound != null) {
    pos.x = Math.max(box.left(bound), Math.min(pos.x, box.right(bound) - outerWidth));
    pos.y = Math.max(box.top(bound), Math.min(pos.y, box.bottom(bound) - height));
  }
  draw(canvas, t, box.construct(pos, { width: outerWidth, height }));
  for (let i = 0; i < length; i++)
    drawItem(
      i,
      box.construct(
        xy.construct(pos.x + padding.x, pos.y + i * (itemHeight + spacing) + padding.y),
        width,
        itemHeight,
      ),
    );
};
