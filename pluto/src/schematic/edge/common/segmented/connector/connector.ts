// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { direction, type location, xy } from "@synnaxlabs/x";

import type { diagram } from "@/vis/diagram/aether";

export type Segment = schematic.Segment;

const travelSegments = (source: xy.XY, ...segments: Segment[]): xy.XY => {
  let current = source;
  for (const segment of segments)
    current = xy.translate(current, segment.direction, segment.length);
  return current;
};

export const segmentsToPoints = (source: xy.XY, segments: Segment[]): xy.XY[] => {
  let current = source;
  return [
    source,
    ...segments.map((s) => {
      current = xy.translate(current, s.direction, s.length);
      return current;
    }),
  ];
};

const STUMP_LENGTH = 10;

const setOrientationOnLength = (or: location.Outer, length: number): number =>
  or === "top" || or === "left" ? -length : length;

const orientationFromLength = (
  direction: direction.Direction,
  length: number,
): location.Outer => {
  if (direction === "x") return length > 0 ? "right" : "left";
  return length > 0 ? "bottom" : "top";
};

const segmentOrientation = (segment: Segment): location.Outer =>
  orientationFromLength(segment.direction, segment.length);

const stump = (orientation: location.Outer): Segment => ({
  direction: direction.construct(orientation),
  length: setOrientationOnLength(orientation, STUMP_LENGTH),
});

const COMPRESSION_THRESHOLD = 4;
const DIRECT_REMOVAL_THRESHOLD = 0.25;

const compressSegments = (segments: Segment[]): Segment[] =>
  removeSameOrientationSegments(
    removeShortSegments(removeSameOrientationSegments(segments)),
  );

const removeShortSegments = (segments: Segment[]): Segment[] => {
  const next: Segment[] = [...segments];
  const ok = segments.findIndex((seg, i) => {
    const mag = Math.abs(seg.length);
    if (mag < COMPRESSION_THRESHOLD) {
      if (i === 0 || i === segments.length - 1) return false;
      if (mag < DIRECT_REMOVAL_THRESHOLD) return true;
      if (segments.length <= 3) return false;
      if (i + 2 < segments.length) {
        const toAdjust = next[i + 2];
        if (toAdjust.direction !== seg.direction) return false;
        next[i + 2] = { ...toAdjust, length: toAdjust.length + seg.length };
      } else {
        const toAdjust = next[i - 2];
        if (toAdjust.direction !== seg.direction) return false;
        next[i - 2] = { ...toAdjust, length: toAdjust.length + seg.length };
      }
      return true;
    }
    return false;
  });
  if (ok !== -1) {
    next.splice(ok, 1);
    return next;
  }
  return next;
};

const removeSameOrientationSegments = (segments: Segment[]): Segment[] => {
  const next: Segment[] = [...segments];
  const idx = segments.findIndex((seg, i) => {
    const prevSeg = next[i - 1];
    if (i === 0 || seg.direction !== prevSeg.direction) return false;

    if (i === 1) {
      const stumpIdx = i - 1;
      const segIdx = i;
      const stumpOrientation = segmentOrientation(prevSeg);
      const segOrientation = segmentOrientation(seg);
      if (stumpOrientation === segOrientation) {
        next[i - 1] = {
          direction: next[i - 1].direction,
          length: next[i - 1].length + next[i].length,
        };
        next.splice(i, 1);
        return true;
      }
      if (Math.abs(prevSeg.length) === STUMP_LENGTH) return false;

      const stumpLength = setOrientationOnLength(stumpOrientation, STUMP_LENGTH);
      const delta = next[stumpIdx].length - stumpLength;
      const nextLength = next[segIdx].length + delta;
      if (Math.abs(nextLength) < STUMP_LENGTH) return false;
      next[stumpIdx] = { ...next[stumpIdx], length: stumpLength };
      next[segIdx] = { ...next[segIdx], length: nextLength };
      return true;
    }

    if (i === segments.length - 1) {
      const stumpIdx = i;
      const segIdx = i - 1;
      const stumpOrientation = segmentOrientation(seg);
      const segOrientation = segmentOrientation(prevSeg);
      if (stumpOrientation === segOrientation) {
        next[i - 1] = {
          direction: next[i - 1].direction,
          length: next[i - 1].length + next[i].length,
        };
        next.splice(i, 1);
        return true;
      }

      if (Math.abs(seg.length) === STUMP_LENGTH) return false;

      const stumpLength = setOrientationOnLength(stumpOrientation, STUMP_LENGTH);
      const delta = next[stumpIdx].length - stumpLength;
      const nextLength = next[segIdx].length + delta;
      if (Math.abs(nextLength) < STUMP_LENGTH) return false;
      next[stumpIdx] = { ...next[stumpIdx], length: stumpLength };
      next[segIdx] = { ...next[segIdx], length: nextLength };
      return true;
    }

    next[i - 1] = {
      direction: next[i - 1].direction,
      length: next[i - 1].length + next[i].length,
    };
    next.splice(i, 1);
    return true;
  });
  if (idx !== -1) return removeSameOrientationSegments(next);
  return next;
};

const findIndexBackwards = (
  segments: Segment[],
  cb: (seg: Segment, i: number) => boolean,
): number => {
  for (let i = segments.length - 1; i >= 0; i--) if (cb(segments[i], i)) return i;
  return -1;
};

const findNonTargetIdx = (
  segments: Segment[],
  cb: (seg: Segment, i: number) => boolean,
  reverse = false,
  ...exclude: number[]
): number => {
  const internalCB = (seg: Segment, i: number): boolean =>
    !exclude.includes(i) && cb(seg, i);
  return reverse
    ? findIndexBackwards(segments, internalCB)
    : segments.findIndex(internalCB);
};

/** EdgePath is the part of an edge that a move of its symbols reads. */
interface EdgePath {
  key: string;
  source: { node: string };
  target: { node: string };
  config: { segments: Segment[] };
}

/**
 * carry moves the dragged path of each edge with the symbols at its ends, whose moves
 * are in deltas. It leaves out an edge whose path stays as it is.
 */
export const carry = (
  edges: readonly EdgePath[],
  deltas: ReadonlyMap<string, xy.XY>,
): { key: string; segments: Segment[] }[] => {
  const updates: { key: string; segments: Segment[] }[] = [];
  for (const { key, source, target, config } of edges) {
    let { segments } = config;
    if (segments.length === 0) continue;
    const sourceDelta = deltas.get(source.node) ?? xy.ZERO;
    const targetDelta = deltas.get(target.node) ?? xy.ZERO;
    if (xy.equals(sourceDelta, targetDelta, 0.001)) continue;
    if (!xy.equals(sourceDelta, xy.ZERO))
      segments = moveSourceNode({ delta: sourceDelta, segments });
    if (!xy.equals(targetDelta, xy.ZERO))
      segments = moveTargetNode({ delta: xy.scale(targetDelta, -1), segments });
    updates.push({ key, segments });
  }
  return updates;
};

interface MoveNodeProps {
  delta: xy.XY;
  segments: Segment[];
}

const moveSourceNode = ({ delta, segments }: MoveNodeProps): Segment[] =>
  compressSegments(moveNodeInternal(delta, segments, false));

const moveTargetNode = ({ delta, segments }: MoveNodeProps): Segment[] =>
  compressSegments(moveNodeInternal(delta, segments, true));

const moveNodeInternal = (
  delta: xy.XY,
  segments: Segment[],
  reverse: boolean,
): Segment[] => {
  let next = [...segments];
  if (delta.x !== 0) next = moveNodeInDirection("x", delta, next, reverse);
  if (delta.y !== 0) next = moveNodeInDirection("y", delta, next, reverse);
  return next;
};

const canAdjustStump = (
  dir: direction.Direction,
  seg: Segment,
  delta: xy.XY,
): boolean => {
  if (seg.direction !== dir) return false;
  const next = { ...seg, length: seg.length - delta[dir] };
  const firstSegOrientation = segmentOrientation(seg);
  const nextFirstSegOrientation = segmentOrientation(next);
  const nextLengthMag = Math.abs(next.length);
  const prevLengthMag = Math.abs(seg.length);
  const isAboveMinLength =
    nextLengthMag > prevLengthMag || nextLengthMag > STUMP_LENGTH;
  const isSameOrientation = firstSegOrientation === nextFirstSegOrientation;
  return isAboveMinLength && isSameOrientation;
};

const moveNodeInDirection = (
  dir: direction.Direction,
  delta: xy.XY,
  segments: Segment[],
  reverse: boolean,
): Segment[] => {
  const swappedDirection = direction.swap(dir);
  // Adjust the stump closest to the node, unless compressing it makes it too small or
  // reverses its orientation.
  const stumpIdx = reverse ? segments.length - 1 : 0;
  const stump = segments[stumpIdx];
  if (canAdjustStump(dir, stump, delta)) {
    const oppositeStump = segments[segments.length - 1];
    if (oppositeStump.direction === dir && Math.abs(stump.length) < STUMP_LENGTH) {
      segments[segments.length - 1] = {
        ...oppositeStump,
        length: oppositeStump.length - delta[dir],
      };
      return segments;
    }
    segments[stumpIdx] = { ...stump, length: stump.length - delta[dir] };
    return segments;
  }

  const oppositeStumpIdx = reverse ? 0 : segments.length - 1;
  const isX = (seg: Segment): boolean => seg.direction === dir;
  const idxToAdjust = findNonTargetIdx(segments, isX, reverse, stumpIdx);
  if (idxToAdjust === oppositeStumpIdx) {
    const oppositeStump = segments[oppositeStumpIdx];
    if (canAdjustStump(dir, oppositeStump, delta)) {
      segments[oppositeStumpIdx] = {
        ...oppositeStump,
        length: oppositeStump.length - delta[dir],
      };
      return segments;
    }
    if (stump.direction === dir && Math.abs(stump.length) > oppositeStump.length)
      segments[stumpIdx] = { ...stump, length: stump.length - delta[dir] };
    else
      segments[oppositeStumpIdx] = {
        ...oppositeStump,
        length: oppositeStump.length - delta[dir],
      };
    return segments;
  }
  // The connector holds one segment in swappedDirection, so split it in half.
  if (idxToAdjust === -1)
    if (segments.length === 1) {
      if (segments[0].direction === dir)
        return [{ direction: dir, length: segments[0].length - delta[dir] }];
      return [
        { direction: swappedDirection, length: segments[0].length / 2 },
        { direction: dir, length: -delta[dir] },
        { direction: swappedDirection, length: segments[0].length / 2 },
      ];
    } else {
      if (stump.direction === dir) {
        segments[stumpIdx] = { ...stump, length: stump.length - delta[dir] };
        return segments;
      }
      return [
        { direction: swappedDirection, length: segments[0].length },
        { direction: dir, length: -delta[dir] },
        ...segments.slice(1),
      ];
    }

  const prev = segments[idxToAdjust];
  segments[idxToAdjust] = { ...prev, length: prev.length - delta[dir] };
  return segments;
};

interface StitchEdgeProps {
  source: diagram.EdgeEndpoint;
  target: diagram.EdgeEndpoint;
  middleSegments: Segment[];
}

/**
 * stitchEdge joins a dragged path to both handles by their stumps. The last run on each
 * axis stretches to meet the target, so the path keeps the shape a person drew when a
 * handle moves. A run that would turn back keeps its length, and a new run at the end
 * closes the gap instead.
 */
export const stitchEdge = ({
  source,
  target,
  middleSegments,
}: StitchEdgeProps): Segment[] => {
  const srcStump = stump(source.orientation);
  const tgtStump = stump(target.orientation);
  const srcTip = travelSegments(source.position, srcStump);
  const tgtTip = travelSegments(target.position, tgtStump);
  const middle = [...middleSegments];
  const end = travelSegments(srcTip, ...middle);
  for (const dir of ["x", "y"] as const) {
    const gap = tgtTip[dir] - end[dir];
    if (Math.abs(gap) < 0.5) continue;
    const last = middle.findLastIndex((s) => s.direction === dir);
    const run = last >= 0 ? middle[last] : null;
    if (run != null && Math.sign(run.length + gap) === Math.sign(run.length))
      middle[last] = { ...run, length: run.length + gap };
    else middle.push({ direction: dir, length: gap });
  }
  return compressSegments([
    srcStump,
    ...middle,
    { ...tgtStump, length: -tgtStump.length },
  ]);
};
