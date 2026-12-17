// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import {
  type Box,
  hasBladeHeight,
  type KindName,
  sized,
} from "@/schematic/node/agitators/drawing";
import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";

/** Kept is a kind, the width and height of the box it keeps in the units of built-in
 * drawings, and where its handle sits in the box, as a share of its size. */
type Kept = readonly [
  kind: KindName,
  width: number,
  height: number,
  x: number,
  y: number,
];

/**
 * OLD maps the name of each agitator that drew before this family to the kind it
 * draws, the box it had, and where its handle "4" sat in that box. Each keeps that box
 * and handle, so its shaft enters at the top of the box and its impellers fill the box
 * where the old ones did, with the drive standing above the box. The rotary mixer keeps
 * its box centered on its line, and its handles "1" and "2".
 */
const OLD = {
  agitator: ["pitched", 88, 86, 0.5, 0.01],
  propeller_agitator: ["propeller", 87, 87, 0.51, 0.02],
  flat_blade_agitator: ["flat", 87, 87, 0.51, 0.02],
  paddle_agitator: ["paddle", 87, 87, 0.51, 0.02],
  cross_beam_agitator: ["gate", 87, 87, 0.51, 0.02],
  helical_agitator: ["ribbon", 87, 87, 0.51, 0.02],
  rotary_mixer: ["rotorStator", 50, 33, 0.5, 0.5],
} as const satisfies Record<string, Kept>;

/** NEW maps the name of each agitator that this family adds to the kind it draws, in
 * the box that the old agitators keep. A side entry agitator's box reaches into its
 * vessel from the left. */
const NEW = {
  anchor_agitator: ["anchor", 87, 87, 0.5, 0.02],
  sawtooth_disperser: ["sawtooth", 87, 87, 0.5, 0.02],
  two_impeller_agitator: ["two", 87, 87, 0.5, 0.02],
  side_entry_agitator: ["side", 87, 87, 0.02, 0.5],
} as const satisfies Record<string, Kept>;

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

/** boxOf returns the box that an agitator or a mixer of kind keeps, in pixels. */
const boxOf = ([, width, height, x, y]: Kept): Box => ({
  dimensions: { width: px(width), height: px(height) },
  at: { x, y },
});

const KEPT = { ...OLD, ...NEW };

/** SIZED maps the name of each agitator and mixer to how it draws for the width of its
 * pipe, inside the box it keeps. */
export const SIZED: Record<keyof typeof KEPT, Custom.Sized> = record.map(
  KEPT,
  (kept: Kept) => sized(kept[0], boxOf(kept)),
);

/** BUILTINS maps the name of each agitator and mixer to its spec, drawn for a pipe of
 * the default width. */
export const BUILTINS: Record<keyof typeof SIZED, schematic.symbol.Spec> = record.map(
  SIZED,
  (s: Custom.Sized) => s.draw(),
);

/** MOUNTED holds the name of each agitator that stands on a vessel's nozzle. Each
 * draws the flange it stands on, so a pipe draws no ends where it meets it. */
export const MOUNTED: ReadonlySet<string> = new Set(
  Object.keys(BUILTINS).filter((name) => name !== "rotary_mixer"),
);

export const HAS_BLADE_HEIGHT: ReadonlySet<string> = new Set(
  record.keys(KEPT).filter((name) => hasBladeHeight(KEPT[name][0])),
);

/** NAMES maps the name of each agitator and mixer to its names. */
export const NAMES = {
  agitator: { name: "Pitched blade turbine", label: "Agitator" },
  propeller_agitator: { name: "Propeller", label: "Propeller agitator" },
  flat_blade_agitator: { name: "Flat blade turbine", label: "Flat blade turbine" },
  paddle_agitator: { name: "Paddle", label: "Paddle agitator" },
  cross_beam_agitator: { name: "Gate agitator", label: "Gate agitator" },
  anchor_agitator: { name: "Anchor", label: "Anchor agitator" },
  helical_agitator: { name: "Helical ribbon", label: "Helical ribbon agitator" },
  sawtooth_disperser: { name: "Sawtooth disperser", label: "Disperser" },
  two_impeller_agitator: { name: "Two impellers", label: "Agitator" },
  side_entry_agitator: { name: "Side entry", label: "Side entry agitator" },
  rotary_mixer: { name: "Inline rotor stator", label: "Rotor stator mixer" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
