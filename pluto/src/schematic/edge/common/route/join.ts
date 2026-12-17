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
  const vertical = Math.abs(a.x - b.x) < Math.abs(a.y - b.y);
  return {
    vertical,
    at: vertical ? b.x : b.y,
    stepped,
    end,
    rigid: end === pts.length - 1,
  };
};

/**
 * start moves the first point of pts onto hub. A rigid main run stays and the hub steps
 * to it. Any other main run slides onto the hub.
 */
const start = (pts: xy.XY[], hub: xy.XY, linked: boolean): xy.XY[] => {
  const arm = armOf(pts);
  const b = pts[arm.end];
  const tail = pts.slice(arm.end + 1);
  if (!arm.rigid)
    return [hub, arm.vertical ? { x: hub.x, y: b.y } : { x: b.x, y: hub.y }, ...tail];
  const meet = arm.vertical ? { x: arm.at, y: hub.y } : { x: hub.x, y: arm.at };
  if (xy.equals(meet, hub, 0.01)) return [hub, b];
  // A fixed port can disagree with the port at the far end of a chain. Keep
  // the offset off the tee so the line does not double back over its branch.
  if (!arm.stepped || linked) {
    const mid = xy.scale(xy.translate(hub, b), 0.5);
    return arm.vertical
      ? [hub, { x: hub.x, y: mid.y }, { x: b.x, y: mid.y }, b]
      : [hub, { x: mid.x, y: hub.y }, { x: mid.x, y: b.y }, b];
  }
  return [hub, meet, b];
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
  const links = new Map<string, [string, string]>();
  const linked = new Set<string>();
  const groups = new disjoint.Sets();
  const chains = new disjoint.Sets();
  const candidates = new Map<
    string,
    { first: string; last: string; axis: "x" | "y" }
  >();
  for (const [line, { path, first, last }] of ends) {
    if (first == null || last == null || path.length > 3) continue;
    if (passive.has(`${first}:${line}`) || passive.has(`${last}:${line}`)) continue;
    // A short step at either end of a link belongs to the tee. Keep a full elbow.
    if (path.length === 3) {
      const a = xy.distance(path[0], path[1]);
      const b = xy.distance(path[1], path[2]);
      if (Math.min(a, b) >= SNAP || Math.max(a, b) < SNAP) continue;
    }
    const delta = xy.sub(path[path.length - 1], path[0]);
    const axis = Math.abs(delta.x) < Math.abs(delta.y) ? "x" : "y";
    candidates.set(line, { first, last, axis });
    chains.union(`${axis}:${first}`, `${axis}:${last}`);
  }
  // Bound the spread of the whole chain. Small steps can add up to a staircase.
  const spans = new Map<string, { lo: number; hi: number }>();
  for (const { first, last, axis } of candidates.values()) {
    const k = chains.find(`${axis}:${first}`);
    const a = at.get(first)![axis];
    const b = at.get(last)![axis];
    const span = spans.get(k);
    spans.set(k, {
      lo: Math.min(span?.lo ?? a, a, b),
      hi: Math.max(span?.hi ?? a, a, b),
    });
  }
  for (const [line, { first, last, axis }] of candidates) {
    const k = `${axis}:${first}`;
    const { lo, hi } = spans.get(chains.find(k))!;
    if (hi - lo >= SNAP && ends.get(line)!.path.length > 2) continue;
    groups.union(k, `${axis}:${last}`);
    linked.add(first);
    linked.add(last);
    links.set(line, [first, last]);
  }
  const fixed = new Map<string, Choice>();
  const stepped = new Map<string, Choice>();
  for (const [line, e] of ends) {
    // Without a fixed port, keep the long leg of a stepped link in place.
    const link = links.has(line);
    if (link && e.path.length === 2) continue;
    for (const [key, pts] of [
      [e.first, e.path],
      [e.last, [...e.path].reverse()],
    ] as const) {
      if (key == null || passive.has(`${key}:${line}`)) continue;
      const arm = armOf(pts);
      if (!arm.rigid) continue;
      const group = groups.find(`${arm.vertical ? "x" : "y"}:${key}`);
      const into = arm.stepped ? stepped : fixed;
      const center = at.get(key)!;
      const bid = {
        at: arm.at,
        off: link ? Infinity : Math.abs(arm.at - (arm.vertical ? center.x : center.y)),
        line,
      };
      const prev = into.get(group);
      if (prev == null || before(bid, prev)) into.set(group, bid);
    }
  }
  const hubOf = (key: string): xy.XY => {
    const c = at.get(key)!;
    const x = groups.find(`x:${key}`);
    const y = groups.find(`y:${key}`);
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
    if (e.first != null) pts = start(pts, hubOf(e.first), linked.has(e.first));
    if (e.last != null)
      pts = start([...pts].reverse(), hubOf(e.last), linked.has(e.last)).reverse();
    out.set(line, simplify(pts));
  }
  return out;
};
