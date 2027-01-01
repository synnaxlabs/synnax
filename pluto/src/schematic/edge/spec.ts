// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { FC } from "react";
import type { z } from "zod";

import type { Node } from "@/schematic/node";

export interface EdgeProps {
  edgeKey: string;
  /** sourceNode and targetNode are the keys of the nodes that the line joins. */
  sourceNode: string;
  targetNode: string;
  selected: boolean;
  onChange: (p: Partial<schematic.EdgeConfig>) => void;
  /** name is the name of the line, which its label draws unless it has its own text. */
  name: string;
  onNameChange: (name: string) => void;
  config: schematic.EdgeConfig;
  /** Whether the schematic outlines the line, as for a hover on its layer. */
  highlighted?: boolean;
  /** Whether the line shows its grips while it is selected. */
  grips?: boolean;
}

export type Edge = FC<EdgeProps>;

/** Glyph is the symbol a signal line repeats along its length. */
export type Glyph = "circle" | "cross";

/** Stroke draws a thin signal line, plain, dashed, or with a repeated glyph. */
export interface Stroke {
  dashed?: boolean;
  heavy?: boolean;
  glyph?: Glyph;
}

/**
 * Tube names the kinds of line that the line layer draws as a tube: a plain tube, a
 * jacketed tube, a hose, or a hydraulic, pneumatic, or vacuum line.
 */
type Tube = "tube" | "jacketed" | "hose" | "hydraulic" | "pneumatic" | "vacuum";
/** Draw is how the line layer draws an edge: as a tube, or as a thin signal stroke. */
export type Draw = Tube | Stroke;

/** tubular returns true when draw is a tube of any kind. */
export const tubular = (draw: Draw): draw is Tube => typeof draw === "string";

export interface Spec<
  Variant extends string = string,
  P extends { variant: Variant } = { variant: Variant },
> {
  key: Variant;
  name: string;
  configZ: z.ZodType<P>;
  Form: FC<Node.FormProps>;
  /** Edge handles selection and dragging. The line layer draws the line itself. */
  Edge: Edge;
  draw: Draw;
  defaultConfig: () => P;
  /** The states a line can read, in the order its properties show them. */
  states: schematic.symbol.State[];
  /** Overrides the default fallback of each color field it lists. */
  colorFallbacks?: Node.ColorFallbacks;
  /** wire is true for a line that carries a signal on a conductor, such as an electric
   * signal or a data link. It passes a container's wall at a feedthrough or a gland,
   * where a line that carries fluid passes at a port. */
  wire?: boolean;
}
