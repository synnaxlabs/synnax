// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import {
  cornerRadius,
  type Line,
  tubeWidth,
} from "@/schematic/edge/common/lines/layout";
import { Path } from "@/schematic/edge/common/path";

// Length of a quadratic corner with unit tangents on either side.
const bend = (cosine: number): number => {
  const a = (1 + cosine) / 2,
    b = 1 - a;
  if (b < 1e-8) return 2;
  if (a < 1e-8) return 1;
  return 1 + (a * Math.asinh(Math.sqrt(b / a))) / Math.sqrt(b);
};

const length = (line: Line): number => {
  const ps = line.drawn ?? line.points;
  let total = Path.lengthOf(ps);
  for (let i = 1; i < ps.length - 1; i++) {
    const u = xy.sub(ps[i], ps[i - 1]),
      v = xy.sub(ps[i + 1], ps[i]);
    const r = Math.min(
      cornerRadius(line.width),
      xy.distance(ps[i - 1], ps[i]) / 2,
      xy.distance(ps[i], ps[i + 1]) / 2,
    );
    if (r > 0) total -= r * (2 - bend(xy.dot(xy.normalize(u), xy.normalize(v))));
  }
  line.joint?.ends.forEach(({ stop, bend: corner }, i) => {
    total -= stop;
    if (corner == null) return;
    const dir = i === 0 ? xy.sub(ps[0], ps[1]) : xy.sub(ps.at(-1)!, ps.at(-2)!);
    const share = corner.share === "whole" ? 1 : corner.share === "half" ? 0.5 : 0;
    total +=
      corner.radius * (share * bend(xy.dot(xy.normalize(dir), corner.toward)) - 1);
  });
  return total;
};

/** Accumulate distance along a continuous bore so a band crosses each joint once.
 * A branch starts a new pattern at the wall of the main. */
export const offsets = (
  lines: Line[],
  configs: ReadonlyMap<string, schematic.EdgeConfig>,
): Map<string, number> => {
  const result = new Map<string, number>();
  if (configs.size < 2) return result;
  const starts = new Map<string, Line>();
  const ends = new Map<string, Line>();
  const keyOf = (p: xy.XY, ln: Line): string =>
    `${p.x},${p.y},${tubeWidth(ln.strokeWidth)}`;
  for (const ln of lines) {
    if (!ln.tubular || !configs.has(ln.key) || ln.variant === "vacuum") continue;
    if (!ln.joint?.ends[0].stop) starts.set(keyOf(ln.points[0], ln), ln);
    if (!ln.joint?.ends[1].stop) ends.set(keyOf(ln.points.at(-1)!, ln), ln);
  }
  const next = new Map<Line, Line>();
  const following = new Set<Line>();
  for (const [k, ln] of ends) {
    const to = starts.get(k);
    if (to == null || ln === to) continue;
    next.set(ln, to);
    following.add(to);
  }
  const walk = (first: Line): void => {
    let at = 0;
    for (
      let ln: Line | undefined = first;
      ln != null && !result.has(ln.key);
      ln = next.get(ln)
    ) {
      result.set(ln.key, at);
      if (next.has(ln)) at += length(ln);
    }
  };
  for (const ln of next.keys()) if (!following.has(ln)) walk(ln);
  for (const ln of next.keys()) if (!result.has(ln.key)) walk(ln);
  return result;
};
