// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";

/** FACE is the thickness of one flange ring. */
const FACE = 2.5;
/** SEAM is the gap between the two rings of a flange pair. */
const SEAM = 1.5;
/** OUT is how far a ring stands out of the pipe's walls. */
const OUT = 3;
/** RADIUS rounds the corners of a ring. */
const RADIUS = 0.75;
/** TUBE is the width of the pipe a flange draws for when no pipe holds it. */
const TUBE = 10;

const n = (v: number): number => Math.round(v * 100) / 100;

/** ring is one flange ring from x0 to x1, across the whole height h. */
const ring = (x0: number, x1: number, h: number): string =>
  `<rect class="pluto--solid" x="${n(x0)}" y="0" width="${n(x1 - x0)}" ` +
  `height="${n(h)}" rx="${RADIUS}" fill="var(--pluto-symbol-display)" stroke="none" />`;

/**
 * pair draws two flange rings with a seam between them, for a pipe of outer width tube.
 * One unit of the drawing is one pixel.
 */
const pair = (tube: number): string => {
  const width = 2 * FACE + SEAM;
  const height = tube + 2 * OUT;
  const view = `0 0 ${n(width)} ${n(height)}`;
  const rings = ring(0, FACE, height) + ring(FACE + SEAM, width, height);
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${view}">${rings}</svg>`;
};

const LEFT: schematic.symbol.Handle = {
  key: "1",
  position: { x: 0, y: 0.5 },
  orientation: "left",
};

const RIGHT: schematic.symbol.Handle = {
  key: "2",
  position: { x: 1, y: 0.5 },
  orientation: "right",
};

// The drawing is in pixels, so it undoes the scale that built-in drawings take.
const PIXELS = 1 / Primitive.BASE_SCALE;

/**
 * flange returns a flange pair in the middle of a pipe of outer width tube: two rings
 * that stand out of its walls and hide its bore, with a seam between them.
 */
export const flange = (tube: number = TUBE): schematic.symbol.Spec =>
  Custom.createBuiltin({
    svg: pair(tube),
    handles: [LEFT, RIGHT],
    scale: PIXELS,
    ...Custom.SOLID_SHAPES,
  });

/**
 * blind returns a blind flange at the end of a pipe of outer width tube: the pipe's
 * ring and the blind plate.
 */
export const blind = (tube: number = TUBE): schematic.symbol.Spec =>
  Custom.createBuiltin({
    svg: pair(tube),
    handles: [LEFT],
    scale: PIXELS,
    ...Custom.SOLID_SHAPES,
  });
