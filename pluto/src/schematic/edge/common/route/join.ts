// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

import { disjoint } from "@/schematic/edge/common/disjoint";
import { simplify, SNAP } from "@/schematic/edge/common/route/route";

/** Junction is a point where several lines start or end. */
export interface Junction {
  key: string;
  /** at is the center of the junction. */
  at: xy.XY;
  /**
   * ends are the lines that meet there, and whether each meets it with its first point.
   * A passive line follows the junction and never decides where it sits.
   */
  ends: Array<{ line: string; first: boolean; passive?: boolean }>;
}

interface Arm {
  /** vertical is true when the arm's main run near the junction is vertical. */
  vertical: boolean;
  /** at is the x of a vertical main run, or the y of a horizontal one. */
  at: number;
  /** stepped is true when the arm takes a short sideways step before its main run. */
  stepped: boolean;
  /** end is the index of the last point of the main run. */
  end: number;
  /** rigid is true when the main run ends at the line's far handle, which holds it. */
  rigid: boolean;
}

/** Choice is a rigid arm that bids to place the junctions of a column or row. */
interface Choice {
  at: number;
  /** off is how far the arm's run lies from its junction's center. */
  off: number;
  line: string;
}

/** before orders bids by distance from the center, then by line key, so the order of
 * the lines never moves a tee. */
const before = (a: Choice, b: Choice): boolean =>
  a.off !== b.off ? a.off < b.off : a.line !== b.line ? a.line < b.line : a.at < b.at;

/** armOf reads the arm of a path that starts at a junction. */
const armOf = (pts: xy.XY[]): Arm => {
  const stepped = pts.length > 2 && xy.distance(pts[0], pts[1]) < SNAP;
  const end = stepped ? 2 : 1;
  const [a, b] = [pts[end - 1], pts[end]];
  const vertical = Math.abs(a.x - b.x) < 0.01;
  return {
    vertical,
    at: vertical ? a.x : a.y,
    stepped,
    end,
    rigid: end === pts.length - 1,
  };
};

/**
 * start moves the first point of pts onto hub. A rigid main run stays and the hub steps
 * to it. Any other main run slides onto the hub.
 */
const start = (pts: xy.XY[], hub: xy.XY): xy.XY[] => {
  const arm = armOf(pts);
  const b = pts[arm.end];
  const tail = pts.slice(arm.end + 1);
  if (!arm.rigid)
    return [hub, arm.vertical ? { x: hub.x, y: b.y } : { x: b.x, y: hub.y }, ...tail];
  const meet = arm.vertical ? { x: arm.at, y: hub.y } : { x: hub.x, y: arm.at };
  return xy.equals(meet, hub, 0.01) ? [hub, b, ...tail] : [hub, meet, b, ...tail];
};

/**
 * join moves each junction onto the runs of the lines that meet it, so that a short
 * sideways step next to a junction becomes a straight tee. Junctions joined by a
 * straight line move together. Only a run that reaches a handle decides where a tee
 * sits: a straight one holds it in place, and a stepped one pulls it across.
 * @returns new paths for the lines that change. The input paths do not change.
 */
export const join = (
  paths: Map<string, xy.XY[]>,
  junctions: Junction[],
): Map<string, xy.XY[]> => {
  const at = new Map<string, xy.XY>();
  // ends holds the path of each line and the junctions at its first and last points.
  const ends = new Map<string, { path: xy.XY[]; first?: string; last?: string }>();
  // A line is passive at one junction, so the set holds junction and line pairs.
  const passive = new Set<string>();
  for (const j of junctions)
    for (const { line, first, passive: p } of j.ends) {
      if (p === true) passive.add(`${j.key}:${line}`);
      const path = paths.get(line);
      if (path == null || path.length < 2) continue;
      if (xy.distance(first ? path[0] : path[path.length - 1], j.at) > 0.5) continue;
      at.set(j.key, j.at);
      const e = ends.get(line) ?? { path };
      e[first ? "first" : "last"] = j.key;
      ends.set(line, e);
    }
  const columns = new disjoint.Sets();
  const rows = new disjoint.Sets();
  const links = new Map<string, [string, string]>();
  for (const [line, { path, first, last }] of ends) {
    if (first == null || last == null || path.length !== 2) continue;
    links.set(line, [first, last]);
    if (Math.abs(path[0].x - path[1].x) < 0.01) columns.union(first, last);
    else if (Math.abs(path[0].y - path[1].y) < 0.01) rows.union(first, last);
  }
  // Each column (row) takes the x (y) of a straight arm through it, else a stepped one.
  const fixed = new Map<string, Choice>();
  const stepped = new Map<string, Choice>();
  for (const [line, e] of ends) {
    if (links.has(line)) continue;
    for (const [key, pts] of [
      [e.first, e.path],
      [e.last, [...e.path].reverse()],
    ] as const) {
      if (key == null || passive.has(`${key}:${line}`)) continue;
      const arm = armOf(pts);
      if (!arm.rigid) continue;
      const group = arm.vertical ? `x:${columns.find(key)}` : `y:${rows.find(key)}`;
      const into = arm.stepped ? stepped : fixed;
      const center = at.get(key)!;
      const bid = {
        at: arm.at,
        off: Math.abs(arm.at - (arm.vertical ? center.x : center.y)),
        line,
      };
      const prev = into.get(group);
      if (prev == null || before(bid, prev)) into.set(group, bid);
    }
  }
  const hubOf = (key: string): xy.XY => {
    const c = at.get(key)!;
    const x = `x:${columns.find(key)}`;
    const y = `y:${rows.find(key)}`;
    return {
      x: (fixed.get(x) ?? stepped.get(x))?.at ?? c.x,
      y: (fixed.get(y) ?? stepped.get(y))?.at ?? c.y,
    };
  };
  const out = new Map(paths);
  for (const [line, e] of ends) {
    let pts = e.path;
    const link = links.get(line);
    if (link != null) {
      const a = hubOf(link[0]);
      const b = hubOf(link[1]);
      const straight = Math.abs(a.x - b.x) < 0.01 || Math.abs(a.y - b.y) < 0.01;
      const mid = (a.y + b.y) / 2;
      out.set(line, straight ? [a, b] : [a, { x: a.x, y: mid }, { x: b.x, y: mid }, b]);
      continue;
    }
    if (e.first != null) pts = start(pts, hubOf(e.first));
    if (e.last != null) pts = start([...pts].reverse(), hubOf(e.last)).reverse();
    out.set(line, simplify(pts));
  }
  return out;
};
