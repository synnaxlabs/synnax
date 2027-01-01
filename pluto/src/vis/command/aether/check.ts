// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, xy } from "@synnaxlabs/x";

import type { draw2d } from "@/vis/draw2d";

/** The space between a value and the check after it, in px. */
export const CHECK_GAP = 5;

// The corners of the check icon of the page, as a share of its size.
const CORNERS: xy.XY[] = [
  { x: 0.14, y: 0.47 },
  { x: 0.395, y: 0.77 },
  { x: 0.86, y: 0.21 },
];
const STROKE = 0.075;

/** @returns the box of a check that follows a value, centered on the value's middle. */
export const checkBox = (after: xy.XY, size: number): box.Box =>
  box.construct(
    { x: after.x + CHECK_GAP, y: after.y - size / 2 },
    { width: size, height: size },
  );

/** @returns the color of a check, quieter than the value, on the fill of its host. */
export const checkColor = (t: theme.Theme, fill?: color.Color): color.Color =>
  fill == null ? t.colors.gray.l8 : theme.mutedTextOn(t, fill);

/** Draws the mark of a value that is what a person asked for. */
export const drawCheck = (
  canvas: draw2d.Canvas,
  b: box.Box,
  stroke: color.Color,
): void => {
  const size = box.width(b);
  const [start, ...rest] = CORNERS.map((c) =>
    xy.translate(box.topLeft(b), xy.scale(c, size)),
  );
  canvas.strokeStyle = color.hex(stroke);
  canvas.lineWidth = size * STROKE;
  canvas.lineCap = "butt";
  canvas.lineJoin = "miter";
  canvas.setLineDash([]);
  canvas.beginPath();
  canvas.moveTo(...xy.couple(start));
  rest.forEach((c) => canvas.lineTo(...xy.couple(c)));
  canvas.stroke();
};
