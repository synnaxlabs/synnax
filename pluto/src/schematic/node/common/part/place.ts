// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type xy } from "@synnaxlabs/x";

import { diagram } from "@/vis/diagram/aether";

/**
 * Frame is where path data drawn along x, on a pipe centered on y = 0, sits in a
 * drawing: x runs along `along` and y along `across`, from `origin`. The two axes have
 * one length and stand square, so a frame turns, scales, mirrors, and moves path data
 * without bending it.
 */
export interface Frame {
  origin: xy.XY;
  along: xy.XY;
  across: xy.XY;
}

/** Placed is path data in the units of a drawing. */
export interface Placed {
  d: string;
  /** box holds d, grown by half the widest pixel of the screen, so two pieces whose
   * boxes do not touch never share a pixel at any zoom. */
  box: box.Box;
}

/** HALF_PIXEL is half the widest pixel of the screen, in pixels at a zoom of 1. */
const HALF_PIXEL = 1 / (2 * diagram.MIN_ZOOM);

const round = (v: number): number => Math.round(v * 1000) / 1000;

const COMMANDS = /([MLHVAZ])([^MLHVAZ]*)/g;

/** ARGS is how many numbers each command that place reads takes. */
const ARGS: Record<string, number> = { M: 2, L: 2, H: 1, V: 1, A: 7, Z: 0 };

/**
 * place returns path data d, drawn in frame f, in the units of the drawing, so pieces
 * in many frames can join into one path. d is in pixels at a zoom of 1, and holds only
 * absolute M, L, H, V, A, and Z commands with circular arcs, as the path data of parts
 * does. place throws on any other command.
 */
export const place = (d: string, { origin, along, across }: Frame): Placed => {
  const scale = Math.hypot(along.x, along.y);
  // A frame that mirrors turns each arc the other way.
  const mirrored = along.x * across.y - along.y * across.x < 0;
  let [x0, y0, x1, y1] = [Infinity, Infinity, -Infinity, -Infinity];
  const to = (x: number, y: number): string => {
    const px = round(origin.x + x * along.x + y * across.x);
    const py = round(origin.y + x * along.y + y * across.y);
    [x0, y0, x1, y1] = [
      Math.min(x0, px),
      Math.min(y0, py),
      Math.max(x1, px),
      Math.max(y1, py),
    ];
    return `${px} ${py}`;
  };
  // The box grows by half a pixel, and past the ends of an arc by its diameter.
  let grow = HALF_PIXEL * scale;
  let read = 0;
  let [x, y] = [0, 0];
  let [sx, sy] = [0, 0];
  let out = "";
  for (const [command, name, args] of d.matchAll(COMMANDS)) {
    read += command.length;
    const v =
      args.trim() === ""
        ? []
        : args
            .trim()
            .split(/[\s,]+/)
            .map(Number);
    if (v.length !== ARGS[name] || v.some(Number.isNaN))
      throw new Error(`place cannot read the path command "${command}"`);
    switch (name) {
      case "M":
      case "L":
        [x, y] = v;
        if (name === "M") [sx, sy] = [x, y];
        out += `${name}${to(x, y)}`;
        break;
      case "H":
        x = v[0];
        out += `L${to(x, y)}`;
        break;
      case "V":
        y = v[0];
        out += `L${to(x, y)}`;
        break;
      case "A": {
        const [rx, ry, rotation, large, sweep] = v;
        if (rx !== ry)
          throw new Error(`place cannot turn the elliptical arc "${command}"`);
        [x, y] = [v[5], v[6]];
        const r = round(rx * scale);
        grow = Math.max(grow, HALF_PIXEL * scale + 2 * r);
        const turn = mirrored ? 1 - sweep : sweep;
        out += `A${r} ${r} ${rotation} ${large} ${turn} ${to(x, y)}`;
        break;
      }
      case "Z":
        [x, y] = [sx, sy];
        out += "Z";
    }
  }
  if (read !== d.length) throw new Error(`place cannot read the path data "${d}"`);
  if (out === "") return { d: "", box: box.ZERO };
  return {
    d: out,
    box: box.construct({ x: x0 - grow, y: y0 - grow }, { x: x1 + grow, y: y1 + grow }),
  };
};

/** Piece is placed path data that fills with one paint. */
export interface Piece<P> extends Placed {
  paint: P;
}

/** Joined is the path data of one or more pieces of one paint, as one path. */
export interface Joined<P> {
  paint: P;
  d: string;
}

const touches = (a: box.Box, b: box.Box): boolean =>
  box.left(a) <= box.right(b) &&
  box.left(b) <= box.right(a) &&
  box.top(a) <= box.bottom(b) &&
  box.top(b) <= box.bottom(a);

/**
 * join joins pieces, given in paint order, into as few paths as paint the same as the
 * pieces one by one. A piece joins the last path of its paint only when it touches
 * nothing in that path or in a path after it, so a join never changes which paint
 * shows where pieces overlap, and never cuts a hole where two pieces wind against each
 * other. Pieces with no path data drop out.
 */
export const join = <P>(pieces: Array<Piece<P>>): Array<Joined<P>> => {
  const paths: Array<{ paint: P; d: string; boxes: box.Box[] }> = [];
  for (const { paint, d, box: b } of pieces) {
    if (d === "") continue;
    let into: (typeof paths)[number] | null = null;
    for (let i = paths.length - 1; i >= 0; i--) {
      const path = paths[i];
      if (path.boxes.some((other) => touches(other, b))) break;
      if (path.paint === paint) {
        into = path;
        break;
      }
    }
    if (into == null) paths.push({ paint, d, boxes: [b] });
    else {
      into.d += d;
      into.boxes.push(b);
    }
  }
  return paths.map(({ paint, d }) => ({ paint, d }));
};
