// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

/** RADIUS is the default corner radius, in pixels. */
const RADIUS = 6;

/**
 * rounded builds an SVG path through coords that rounds each corner with a quadratic
 * curve of the given radius. A corner between short runs rounds less, so a curve never
 * takes more than half of a run.
 */
export const rounded = (coords: xy.XY[], radius: number = RADIUS): string => {
  if (coords.length === 0) return "";
  let path = `M${coords[0].x},${coords[0].y}`;
  for (let i = 1; i < coords.length - 1; i++) {
    const a = coords[i - 1];
    const b = coords[i];
    const c = coords[i + 1];
    const r = Math.min(radius, xy.distance(a, b) / 2, xy.distance(b, c) / 2);
    if (r <= 0) {
      path += `L${b.x},${b.y}`;
      continue;
    }
    const from = xy.translate(b, xy.scale(xy.normalize(xy.sub(a, b)), r));
    const to = xy.translate(b, xy.scale(xy.normalize(xy.sub(c, b)), r));
    path += `L${from.x},${from.y}Q${b.x},${b.y} ${to.x},${to.y}`;
  }
  const end = coords[coords.length - 1];
  return coords.length === 1 ? path : `${path}L${end.x},${end.y}`;
};
