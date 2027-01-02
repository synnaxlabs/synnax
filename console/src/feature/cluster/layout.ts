// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { dimensions, xy } from "@synnaxlabs/x";

import { UNKNOWN_STEP } from "@/feature/cluster/step";

/** The width of the circle of a Core, before the picture scales. */
export const CORE_SIZE = 224;
export const CORE_RADIUS = CORE_SIZE / 2;

/** The room around each Core that no other Core takes. */
const CORE_GAP = 36;
/** The room between a Core and a link that is not its own. */
const LINK_GAP = 32;
/** The distance between two Cores with no way between them. */
const APART = CORE_SIZE + 280;

/** The two Cores of a link, by their places in the list of Cores. */
export interface Ends {
  a: number;
  b: number;
}

/** A link between two Cores. */
export interface Edge extends Ends {
  /** The step of its delay. Unknown while it is absent. */
  step?: number;
}

/** An edge with the distance that it asks for between the centers of its two Cores. */
interface Line extends Ends {
  length: number;
}

const MIN_LENGTH = CORE_SIZE + 92;
/** What each step of a delay adds to its link. */
const STEP_LENGTH = 27;

/** @returns the distance that a link asks for between its two Cores. */
const lengthOf = (step = UNKNOWN_STEP): number => MIN_LENGTH + STEP_LENGTH * step;

/** The space that six Cores need, in square pixels. */
const ROOM_AREA = 980 * 640;
const ROOM_CORES = 6;
const ROOM_STEP = 1.05;

/** @returns how far from the middle of its room the center of a Core can be. */
const reachOf = ({ width, height }: dimensions.Dimensions): xy.XY => ({
  x: Math.max(1, width / 2 - CORE_RADIUS),
  y: Math.max(1, height / 2 - CORE_RADIUS),
});

const degreesOf = (count: number, edges: Ends[]): number[] => {
  const degrees = Array.from({ length: count }, () => 0);
  for (const { a, b } of edges) {
    degrees[a]++;
    degrees[b]++;
  }
  return degrees;
};

/** Of a ring, the part that a layout can fill with Cores. */
const RING_USE = 0.9;

/** @returns how many Cores fit side by side around the edge of the room. */
const ringOf = (room: dimensions.Dimensions): number => {
  const { x, y } = reachOf(room);
  const around = 2 * Math.PI * Math.sqrt((x * x + y * y) / 2);
  return (RING_USE * around) / (CORE_SIZE + CORE_GAP);
};

/**
 * @returns the smallest room of a shape, its width over its height, that holds the
 * Cores. The Cores around the one with the most links must fit on one ring, or some
 * would hide the links of others.
 */
const createRoom = (
  count: number,
  edges: Ends[],
  shape: number,
): dimensions.Dimensions => {
  const ring = Math.max(0, ...degreesOf(count, edges));
  const area = ROOM_AREA * Math.max(1, count / ROOM_CORES);
  let room = { width: Math.sqrt(area * shape), height: Math.sqrt(area / shape) };
  while (ringOf(room) < ring)
    room = { width: room.width * ROOM_STEP, height: room.height * ROOM_STEP };
  return room;
};

// The layout takes distances many thousand times, so it skips the parsing of xy.
const distance = (a: xy.XY, b: xy.XY): number => Math.hypot(a.x - b.x, a.y - b.y);

/** @returns the point of the line from a to b that is nearest to p. */
export const nearestOn = (p: xy.XY, a: xy.XY, b: xy.XY): xy.XY => {
  const x = b.x - a.x;
  const y = b.y - a.y;
  const part = ((p.x - a.x) * x + (p.y - a.y) * y) / (x * x + y * y || 1);
  const t = Math.max(0, Math.min(1, part));
  return { x: a.x + t * x, y: a.y + t * y };
};

const sideOf = (p: xy.XY, q: xy.XY, r: xy.XY): number =>
  Math.sign((q.x - p.x) * (r.y - p.y) - (q.y - p.y) * (r.x - p.x));

const isCrossing = (points: xy.XY[], l: Ends, m: Ends): boolean => {
  if (l.a === m.a || l.a === m.b || l.b === m.a || l.b === m.b) return false;
  const [p, q, r, s] = [points[l.a], points[l.b], points[m.a], points[m.b]];
  return sideOf(p, q, r) !== sideOf(p, q, s) && sideOf(r, s, p) !== sideOf(r, s, q);
};

/** What the steps of a layout read, worked out once. */
interface Plan {
  edges: Line[];
  /** The links of each Core. */
  links: Line[][];
  /** Whether a link joins each two Cores. */
  isLinked: boolean[][];
  /** The distance along the links between each two Cores. Infinity with no way. */
  ways: number[][];
  /** How far from the middle the center of a Core can be. */
  reach: xy.XY;
  /** The places that hold the Cores back, so that a change stays near its link. */
  held?: Hold;
}

/** Where the Cores were, and how much those places count. */
interface Hold {
  points: xy.XY[];
  weight: number;
}

/** Makes the links of a Core with many of them long enough for a ring around it. */
const lengthen = (count: number, edges: Line[]): Line[] => {
  const degrees = degreesOf(count, edges);
  return edges.map((edge) => {
    const around = Math.max(degrees[edge.a], degrees[edge.b]) * (CORE_SIZE + CORE_GAP);
    return { ...edge, length: Math.max(edge.length, around / (2 * Math.PI)) };
  });
};

const planOf = (count: number, given: Line[], room: dimensions.Dimensions): Plan => {
  const edges = lengthen(count, given);
  const ways = Array.from({ length: count }, (_, i) =>
    Array.from({ length: count }, (_, j) => (i === j ? 0 : Infinity)),
  );
  for (const { a, b, length } of edges) ways[a][b] = ways[b][a] = length;
  for (let k = 0; k < count; k++)
    for (let i = 0; i < count; i++)
      for (let j = 0; j < count; j++)
        ways[i][j] = Math.min(ways[i][j], ways[i][k] + ways[k][j]);
  const isLinked = ways.map((_, i) => ways.map((_, j) => i === j));
  for (const { a, b } of edges) isLinked[a][b] = isLinked[b][a] = true;
  return {
    edges,
    isLinked,
    links: ways.map((_, i) => edges.filter(({ a, b }) => a === i || b === i)),
    ways,
    reach: reachOf(room),
  };
};

/** @returns how many links cross one of own. */
const crossingsOf = (points: xy.XY[], own: Line[], edges: Line[]): number => {
  let count = 0;
  for (const l of own) for (const m of edges) if (isCrossing(points, l, m)) count++;
  return count;
};

/** Moves p away from another point. */
const push = (p: xy.XY, from: xy.XY, by: number): void => {
  const far = distance(p, from) || 1;
  const { x, y } = p;
  p.x += (by * (x - from.x)) / far;
  p.y += (by * (y - from.y)) / far;
};

/** How much more a link counts than the way between two Cores with no link. */
const LINK_WEIGHT = 12;
/**
 * How much the place that holds a Core counts beside the way to another Core. The
 * first picture follows its delays. Then a person knows the places, so they count more.
 */
const FIRST_HOLD = 4 / (MIN_LENGTH * MIN_LENGTH);
const NEXT_HOLD = 12 / (MIN_LENGTH * MIN_LENGTH);

/** Moves one Core to where its distances to all others fit best. */
const pull = (
  points: xy.XY[],
  i: number,
  { ways, edges, links, isLinked, held }: Plan,
): void => {
  const p = points[i];
  let [x, y, sum] = [0, 0, 0];
  for (let j = 0; j < points.length; j++) {
    if (i === j) continue;
    const q = points[j];
    const far = distance(p, q) || 1;
    const isApart = ways[i][j] === Infinity;
    if (isApart && far >= APART) continue;
    const length = isApart ? APART : ways[i][j];
    const weight = (isLinked[i][j] ? LINK_WEIGHT : 1) / (length * length);
    x += weight * (q.x + (length * (p.x - q.x)) / far);
    y += weight * (q.y + (length * (p.y - q.y)) / far);
    sum += weight;
  }
  if (held != null) {
    x += held.weight * held.points[i].x;
    y += held.weight * held.points[i].y;
    sum += held.weight;
  }
  if (sum === 0) return;
  const before = { ...p };
  const crossings = crossingsOf(points, links[i], edges);
  p.x = x / sum;
  p.y = y / sum;
  // No move makes links cross.
  if (crossingsOf(points, links[i], edges) > crossings) Object.assign(p, before);
};

/**
 * Takes Cores off each other, and off the links that are not theirs. Two linked Cores
 * keep room for their link and its text.
 */
const separate = (points: xy.XY[], { edges, isLinked }: Plan): void => {
  for (const { a, b } of edges)
    for (let i = 0; i < points.length; i++) {
      if (i === a || i === b) continue;
      const near = nearestOn(points[i], points[a], points[b]);
      const missing = CORE_RADIUS + LINK_GAP - distance(points[i], near);
      if (missing > 0) push(points[i], near, missing);
    }
  for (let i = 0; i < points.length; i++)
    for (let j = i + 1; j < points.length; j++) {
      const least = isLinked[i][j] ? MIN_LENGTH : CORE_SIZE + CORE_GAP;
      const missing = least - distance(points[i], points[j]);
      if (missing <= 0) continue;
      const before = { ...points[i] };
      push(points[i], points[j], missing / 2);
      push(points[j], before, missing / 2);
    }
};

const middleOf = (values: number[]): number =>
  (Math.min(...values) + Math.max(...values)) / 2;

/** Puts the picture in the middle of its room, and each Core inside it. */
const center = (points: xy.XY[], reach: xy.XY): void => {
  const x = middleOf(points.map((p) => p.x));
  const y = middleOf(points.map((p) => p.y));
  for (const p of points) {
    p.x = Math.max(-reach.x, Math.min(reach.x, p.x - x));
    p.y = Math.max(-reach.y, Math.min(reach.y, p.y - y));
  }
};

/** A step that moves no Core further than this, in pixels, is the last one. */
const STILL = 0.05;

const solve = (start: xy.XY[], plan: Plan, steps: number): xy.XY[] => {
  let points = start;
  for (let step = 0; step < steps; step++) {
    const next = points.map((p) => ({ ...p }));
    for (let i = 0; i < next.length; i++) pull(next, i, plan);
    separate(next, plan);
    center(next, plan.reach);
    const moved = Math.max(...next.map((p, i) => distance(p, points[i])));
    points = next;
    if (moved < STILL) break;
  }
  return points;
};

const POLISH_STEPS = 60;

/** Takes apart the Cores that the edge of the room pushed together. */
const polish = (points: xy.XY[], plan: Plan): xy.XY[] => {
  const polished = points.map((p) => ({ ...p }));
  for (let step = 0; step < POLISH_STEPS; step++) {
    separate(polished, plan);
    center(polished, plan.reach);
  }
  return polished;
};

/** @returns how far a picture is from a good one. Lower is better. */
const costOf = (points: xy.XY[], { edges, reach }: Plan): number => {
  let cost = crossingsOf(points, edges, edges);
  for (const l of edges) {
    const far = distance(points[l.a], points[l.b]);
    cost += (3 * Math.abs(far / l.length - 1)) / edges.length;
    // A link behind a Core that is not its own looks like a link of that Core.
    for (let i = 0; i < points.length; i++) {
      if (i === l.a || i === l.b) continue;
      const near = nearestOn(points[i], points[l.a], points[l.b]);
      if (distance(points[i], near) < CORE_RADIUS + LINK_GAP / 2) cost += 2;
    }
  }
  let [x, y] = [0, 0];
  for (let i = 0; i < points.length; i++) {
    x += points[i].x;
    y += points[i].y;
    for (let j = i + 1; j < points.length; j++)
      if (distance(points[i], points[j]) < CORE_SIZE + CORE_GAP / 4) cost += 3;
  }
  // No side of the room stays empty.
  return (
    cost + (Math.abs(x) / reach.x + Math.abs(y) / reach.y) / (2 * points.length || 1)
  );
};

/** The same numbers on each call, so the same links always give the same picture. */
const createDice = (): (() => number) => {
  let state = 7;
  return () => {
    state = (state * 48_271) % 2_147_483_647;
    return state / 2_147_483_647;
  };
};

/** Puts the Cores on a ring in a chance order, with the hub, if any, in the middle. */
const createStart = (dice: () => number, { links, reach }: Plan, hub: number) => {
  const ring = links
    .map((_, i) => ({ i, at: dice() }))
    .filter(({ i }) => i !== hub)
    .sort((a, b) => a.at - b.at);
  const turn = dice() * 2 * Math.PI;
  const start = links.map(() => ({ x: 0, y: 0 }));
  ring.forEach(({ i }, place) => {
    const angle = turn + (2 * Math.PI * place) / ring.length;
    start[i] = { x: Math.cos(angle) * reach.x, y: Math.sin(angle) * reach.y };
  });
  return start;
};

/** A larger picture gets fewer tries, so that the page does not wait for it. */
const TRY_BUDGET = 900;
const MAX_TRIES = 120;
const MIN_TRIES = 8;
/** For each try, how many starts are drawn to find one with few crossings. */
const DRAWS = 20;
const QUICK_STEPS = 30;
const FINAL_STEPS = 300;
const FINALISTS = 3;
/** The steps of a round, in which each Core is held near its place before the round. */
const ROUND_STEPS = 10;
/** The rounds after which a picture of 50 Cores is at rest. */
const FIRST_ROUNDS = 12;
/** A new delay gets fewer rounds: the links near it change, and the rest stays. */
const NEXT_ROUNDS = 4;
/** A round that moves no Core further than this, in pixels, is the last one. */
const RESTING = 1;

/** Where each Core is, from the middle of a room. */
export interface Picture {
  points: xy.XY[];
  room: dimensions.Dimensions;
}

/**
 * Places Cores so that few links cross. The same Cores, links, and shape always give
 * the same picture. It knows no delays: {@link stretch} puts them in.
 * @param shape - The width of the picture over its height.
 */
export const arrange = (count: number, edges: Ends[], shape: number): Picture => {
  const room = createRoom(count, edges, shape);
  if (count === 0) return { points: [], room };
  const plan = planOf(
    count,
    edges.map(({ a, b }) => ({ a, b, length: lengthOf() })),
    room,
  );
  const dice = createDice();
  const degrees = degreesOf(count, edges);
  const hub = degrees.indexOf(Math.max(...degrees));
  const tries = Math.max(
    MIN_TRIES,
    Math.min(MAX_TRIES, Math.round(TRY_BUDGET / (count * Math.sqrt(count)))),
  );
  const rank = (pictures: xy.XY[][]): xy.XY[][] =>
    pictures
      .map((points) => ({ points, cost: costOf(points, plan) }))
      .sort((a, b) => a.cost - b.cost)
      .map(({ points }) => points);
  // No step takes a crossing away for certain, so the starts with the fewest go first.
  const starts = Array.from({ length: tries * DRAWS }, (_, i) =>
    createStart(dice, plan, i % 2 === 0 ? hub : -1),
  )
    .map((start) => ({ start, crossings: crossingsOf(start, plan.edges, plan.edges) }))
    .sort((a, b) => a.crossings - b.crossings)
    .slice(0, tries)
    .map(({ start }) => start);
  const finalists = rank(starts.map((start) => solve(start, plan, QUICK_STEPS)))
    .slice(0, FINALISTS)
    .map((points) => polish(solve(points, plan, FINAL_STEPS), plan));
  return { points: rank(finalists)[0], room };
};

/** How much shorter than its delay asks for a link can be before the room grows. */
const SQUEEZED = 0.15;
const GROWTH = 1.07;
/** The circles shrink as the room grows, so it stops while their words still fit. */
const MAX_GROWTH = 1.15;

/** @returns how much shorter the most squeezed link is than it asks for. */
const squeezeOf = (points: xy.XY[], { edges }: Plan): number =>
  Math.max(
    0,
    ...edges.map(({ a, b, length }) => 1 - distance(points[a], points[b]) / length),
  );

/**
 * Makes each link as long as its delay asks for, from the places in a picture. It never
 * turns the picture, so the eye can follow. The room grows while it squeezes a link,
 * and never shrinks, so a delay that goes up and down does not change each circle.
 * @param isFirst - Whether the picture still has no delays in it.
 */
export const stretch = (
  { points, room: given }: Picture,
  edges: Edge[],
  isFirst: boolean,
): Picture => {
  const isEven = edges.every(({ step = UNKNOWN_STEP }) => step === UNKNOWN_STEP);
  if (isFirst && isEven) return { points, room: given };
  const lines = edges.map(({ a, b, step }) => ({ a, b, length: lengthOf(step) }));
  const [rounds, weight] = isFirst
    ? [FIRST_ROUNDS, FIRST_HOLD]
    : [NEXT_ROUNDS, NEXT_HOLD];
  const settleIn = (start: xy.XY[], plan: Plan): xy.XY[] => {
    let now = start;
    for (let round = 0; round < rounds; round++) {
      const held = { points: now, weight };
      const next = polish(solve(now, { ...plan, held }, ROUND_STEPS), plan);
      const moved = Math.max(0, ...next.map((p, i) => distance(p, now[i])));
      now = next;
      if (moved < RESTING) break;
    }
    return now;
  };
  const { width: least } = createRoom(points.length, edges, given.width / given.height);
  let room = given;
  let plan = planOf(points.length, lines, room);
  let now = settleIn(points, plan);
  while (squeezeOf(now, plan) > SQUEEZED && room.width * GROWTH <= least * MAX_GROWTH) {
    room = { width: room.width * GROWTH, height: room.height * GROWTH };
    plan = { ...plan, reach: reachOf(room) };
    now = settleIn(now, plan);
  }
  return { points: now, room };
};

/** Opens a small picture by at most this much, so that it fills its space. */
const MAX_SPREAD = 1.4;

const spreadOf = (values: number[], reach: number): number =>
  reach / Math.max(1, ...values.map(Math.abs));

/** A picture at the size of the space that it is shown in. */
export interface Fitted {
  points: xy.XY[];
  /** How much smaller the Cores are than {@link CORE_SIZE}, at most 1. */
  scale: number;
}

/** Scales a picture to a space, and opens it where the space has room to spare. */
export const fit = (
  { points, room }: Picture,
  space: dimensions.Dimensions,
): Fitted => {
  const scale = Math.min(1, space.width / room.width, space.height / room.height);
  const reach = reachOf({ width: space.width / scale, height: space.height / scale });
  const x = points.map((p) => p.x);
  const y = points.map((p) => p.y);
  const by = Math.max(
    1,
    Math.min(MAX_SPREAD, spreadOf(x, reach.x), spreadOf(y, reach.y)),
  );
  return { points: points.map((p) => ({ x: p.x * by, y: p.y * by })), scale };
};
