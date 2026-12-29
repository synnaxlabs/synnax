// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";
import { test } from "vitest";

import { Crossings } from "@/schematic/edge/common/lines/crossings";
import { walls } from "@/schematic/edge/common/lines/walls";
import { GroupBox } from "@/schematic/node/groupBox";

// Finds the wall crossings of a schematic of 10 containers and 200 lines, as each
// layout does, beside the crossings of the lines with each other.

const CONTAINERS = 10;
const LINES = 200;
const DIMS = { width: 300, height: 200 };

// A fixed sequence, so each run times the same schematic.
let state = 7;
const random = (): number => {
  state = (state * 1103515245 + 12345) % 2 ** 31;
  return state / 2 ** 31;
};

/** Sealed cans and enclosed cabinets, five across, 100 apart: each marks every line.
 * The diagram builds their rings on each layout. */
const createWalls = (): walls.Keyed[] =>
  Array.from({ length: CONTAINERS }, (_, i) => {
    const kind: schematic.WallKind = i % 2 === 0 ? "sealed" : "enclosure";
    const wall: schematic.Wall = {
      kind,
      outline: { type: "builtin", name: GroupBox.KIND_OUTLINES[kind] },
      dimensions: DIMS,
    };
    const origin = { x: (i % 5) * 400, y: Math.floor(i / 5) * 300 };
    return { key: `c${i}`, kind, rings: GroupBox.boundaryOf(wall, origin) };
  });
const WALLS = createWalls();

/** HULL_POINTS is how many points a trace takes along an ellipse that fills a
 * container 300 by 200, at one every 2 pixels. */
const HULL_POINTS = 400;

/** HULLS are the same containers with custom outlines, each traced as an ellipse. */
const HULLS: walls.Keyed[] = WALLS.map(({ key, kind }, i) => {
  const origin = { x: (i % 5) * 400, y: Math.floor(i / 5) * 300 };
  const points = Array.from({ length: HULL_POINTS }, (_, k) => {
    const a = (2 * Math.PI * k) / HULL_POINTS;
    return {
      x: origin.x + 150 + 140 * Math.cos(a),
      y: origin.y + 100 + 90 * Math.sin(a),
    };
  });
  return { key, kind, rings: [{ points, halves: points.map(() => 1) }] };
});

/** Lines that run across, then down, then across, between points spread over the
 * containers, as routed lines do. Half are wires. */
const RUNS: walls.Run[] = Array.from({ length: LINES }, (_, i) => {
  const [x0, y0] = [random() * 2000, random() * 600];
  const [x1, y1] = [random() * 2000, random() * 600];
  const mid = (x0 + x1) / 2;
  const points: xy.XY[] = [
    { x: x0, y: y0 },
    { x: mid, y: y0 },
    { x: mid, y: y1 },
    { x: x1, y: y1 },
  ];
  return { key: `l${i}`, points, wire: i % 2 === 1 };
});

const CROSSING_RUNS: Crossings.Run[] = RUNS.map(({ key, points, wire }) => ({
  key,
  points,
  width: wire ? 1.5 : 10,
}));

const found = walls.cross(RUNS, WALLS);
const count = [...found.values()].reduce((n, list) => n + list.length, 0);

test(`cross the walls of ${CONTAINERS} containers with ${LINES} lines`, async ({
  bench,
}) => {
  console.log(`${count} wall crossings on ${found.size} lines`);
  await bench.compare(
    bench("wall crossings", () => void walls.cross(RUNS, WALLS)),
    bench("wall crossings, traced custom hulls", () => void walls.cross(RUNS, HULLS)),
    bench("rings of the walls", () => void createWalls()),
    bench("line crossings, for scale", () => void Crossings.cross(CROSSING_RUNS)),
  );
});
