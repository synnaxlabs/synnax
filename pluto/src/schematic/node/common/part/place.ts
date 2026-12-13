// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";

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

const round = (v: number): number => Math.round(v * 1000) / 1000;

const COMMANDS = /([MLHVAZ])([^MLHVAZ]*)/g;

/** ARGS is how many numbers each command that place reads takes. */
const ARGS: Record<string, number> = { M: 2, L: 2, H: 1, V: 1, A: 7, Z: 0 };

/**
 * place returns path data d, drawn in frame f, in the units of the drawing, so the
 * drawing needs no SVG transform for it. An SVG transform starts a paint chunk of its
 * own in the browser, which the compositor sorts on every frame. d holds only absolute
 * M, L, H, V, A, and Z commands with circular arcs, as the path data of parts does.
 * place throws on any other command.
 */
export const place = (d: string, { origin, along, across }: Frame): string => {
  const scale = Math.hypot(along.x, along.y);
  // A frame that mirrors turns each arc the other way.
  const mirrored = along.x * across.y - along.y * across.x < 0;
  const to = (x: number, y: number): string =>
    `${round(origin.x + x * along.x + y * across.x)} ` +
    `${round(origin.y + x * along.y + y * across.y)}`;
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
  return out;
};
