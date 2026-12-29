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

import type { Cycle } from "@/schematic/node/common/custom/builtin";
import type { Frame } from "@/schematic/node/common/custom/Drawing";
import { createSpecCache } from "@/schematic/node/common/custom/specCache";

/** Tubes holds the outer width of the pipe on each handle of a symbol, by its key. */
export type Tubes = ReadonlyMap<string, number>;

/** @returns the outer width of the widest pipe in tubes, or undefined for none. */
export const widest = (tubes?: Tubes): number | undefined =>
  tubes == null || tubes.size === 0 ? undefined : Math.max(...tubes.values());

/** SETTINGS are the fields of a node that size one part of its drawing. */
export const SETTINGS = [
  "shaftLength",
  "impellerDiameter",
  "impellerHeight",
  "mountingHeight",
  "portSpacing",
  "stackHeight",
  "coilDepth",
  "coilSpan",
  "impellerSpacing",
  "probeDepth",
  "turns",
  "tubeSize",
] as const satisfies readonly (keyof schematic.SymbolNodeConfig)[];

/** Setting is a field of a node that sizes one part of its drawing. */
export type Setting = (typeof SETTINGS)[number];

/** Winding is the turns and the tubing that a coil draws, and the most that fit it. */
export interface Winding {
  turns: number;
  tubeSize: number;
  maxTurns: number;
  maxTubeSize: number;
}

/** Dimension describes one adjustable length in the unturned frame at unit scale. */
export interface Dimension {
  key: Exclude<Setting, keyof Winding>;
  label: string;
  value: number;
  min: number;
  max: number;
  at: xy.XY;
  axis: "x" | "y";
  /** Length added by moving the grip one pixel along its axis. */
  multiplier: number;
}

/** TeeBody is what a tee draws over its joint in place of an ends look. */
export type TeeBody = "olet" | "block";

/** Definition is one built-in symbol: its names, how it draws, and how a diagram treats
 * it. */
export interface Definition {
  /** name is what the symbols toolbar shows, under the heading of its group. */
  name: string;
  /** label is the name that a new node takes. Defaults to name. */
  label?: string;
  /** spec is the drawing with no pipes, which "Duplicate to" copies. */
  spec: schematic.symbol.Spec;
  /**
   * draw returns the drawing for the pipes on the handles and the settings of a node,
   * at a scale. Absent, the symbol always draws its spec.
   */
  draw?: (
    tubes?: Tubes,
    scale?: number,
    config?: schematic.SymbolNodeConfig,
  ) => schematic.symbol.Spec;
  /**
   * frame is the box that a node keeps at any size of its drawing, so the positions
   * that schematics stored keep their meaning. Absent, a node keeps the box of spec.
   */
  frame?: Frame;
  /** settings are the fields of a node that the drawing reads. */
  settings?: readonly Setting[];
  /** dimensions returns the lengths that a person can drag. */
  dimensions?: (config: schematic.SymbolNodeConfig, tubes?: Tubes) => Dimension[];
  /** winding returns the winding of a coil. */
  winding?: (config: schematic.SymbolNodeConfig) => Winding;
  /** cycle moves the working parts of a pump. */
  cycle?: Cycle;
  /** minScale is the least scale that a node takes. */
  minScale?: number;
  /** pipeSized is true when the pipe sets the size, so a node takes no scale. */
  pipeSized?: boolean;
  /** linePart is true for a part that its pipe runs under to its center. */
  linePart?: boolean;
  /**
   * ownEnds is true when the drawing sets how each pipe ends where it meets the symbol,
   * or holds the keys of the handles where it does. The others take the ends style.
   */
  ownEnds?: true | readonly string[];
  /** flangeFaced is true when the ends of the drawing are flange faces, so a flanged
   * pipe adds only its own ring there. */
  flangeFaced?: boolean;
  /** inline is true for a symbol with one stream and no command, such as a meter or a
   * check valve, where a pipe runs on. A line part needs none. */
  inline?: boolean;
  /** mounted is true for a symbol that stands on the nozzle of a vessel. Its one handle
   * joins the nozzle through a short pipe. */
  mounted?: boolean;
  /** junction is set for a symbol where lines meet at the center. */
  junction?: { body?: TeeBody };
  /** labelInside is true when a new node starts its label inside its drawing. */
  labelInside?: boolean;
}

/** Sized is how a built-in symbol draws inside a box that keeps its size. */
export interface Sized
  extends
    Required<Pick<Definition, "spec" | "draw" | "frame">>,
    Pick<Definition, "settings" | "dimensions" | "cycle"> {}

/** LinePart is how a line part draws. */
export interface LinePart
  extends
    Required<Pick<Definition, "spec" | "draw" | "linePart" | "ownEnds">>,
    Pick<Definition, "settings" | "dimensions"> {}

/** DrawLinePart draws a line part for a pipe of outer width tube, or of the default
 * width. length is the one that the settings of a node give it, if any. */
export type DrawLinePart = (
  tube?: number,
  scale?: number,
  tubes?: Tubes,
  length?: number,
) => schematic.symbol.Spec;

/** createLinePart returns how the line part that draw draws fits its pipes. lengthOf
 * returns the length that the settings of a node give it. */
export const createLinePart = (
  draw: DrawLinePart,
  lengthOf?: (
    config: schematic.SymbolNodeConfig,
    tube?: number,
    scale?: number,
  ) => number | undefined,
): LinePart => {
  const spec = draw();
  const cached = createSpecCache();
  return {
    spec,
    linePart: true,
    ownEnds: true,
    draw: (tubes, scale, config) => {
      const tube = widest(tubes);
      const length = config == null ? undefined : lengthOf?.(config, tube, scale);
      if (tube == null && length == null) return spec;
      // With no pipe to fit, the drawing scales as a whole.
      const at = tube == null ? 1 : scale;
      const widths = spec.handles.map(({ key }) => tubes?.get(key));
      return cached([length, at, tube, ...widths].join(), () =>
        draw(tube, at, tubes, length),
      );
    },
  };
};
