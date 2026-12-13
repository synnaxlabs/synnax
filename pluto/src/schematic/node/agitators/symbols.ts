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

import { type Box, type KindName, sized } from "@/schematic/node/agitators/drawing";
import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";

/** Kept is a kind, and the box it keeps in the units of built-in drawings: the width,
 * the height, and where across it the shaft runs, as a share of the width. */
type Kept = readonly [kind: KindName, width: number, height: number, x: number];

/**
 * OLD maps the name of each agitator that drew before this family to the kind it
 * draws and the box it had. Each keeps that box and its handle "4", which now sits at
 * the middle of the box's bottom edge, where the drive stands on its flange. The rotary
 * mixer keeps its box centered on its line, and its handles "1" and "2".
 */
const OLD = {
  agitator: ["pitched", 88, 86, 0.5],
  propeller_agitator: ["propeller", 87, 87, 0.5],
  flat_blade_agitator: ["flat", 87, 87, 0.5],
  paddle_agitator: ["paddle", 87, 87, 0.5],
  cross_beam_agitator: ["gate", 87, 87, 0.5],
  helical_agitator: ["ribbon", 87, 87, 0.5],
  rotary_mixer: ["rotorStator", 50, 33, 0.5],
} as const satisfies Record<string, Kept>;

/** NEW maps the name of each agitator that this family adds to the kind it draws, in
 * a box the size that the old agitators keep. */
const NEW = {
  anchor_agitator: ["anchor", 87, 87, 0.5],
  sawtooth_disperser: ["sawtooth", 87, 87, 0.5],
  two_impeller_agitator: ["two", 87, 87, 0.5],
  side_entry_agitator: ["side", 87, 87, 0.5],
} as const satisfies Record<string, Kept>;

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

/**
 * boxOf returns the box an agitator of kind keeps: the box behind its handle, which
 * holds its drive, so the pipe that joins the handle to a nozzle leaves the box at
 * once and runs straight. The shaft and impellers reach past the box into the vessel.
 * A side entry agitator's box stands to the left of its handle.
 */
const boxOf = ([kind, width, height, x]: Kept): Box => {
  const dimensions = { width: px(width), height: px(height) };
  if (kind === "rotorStator") return { dimensions, at: { x: 0.5, y: 0.5 } };
  if (kind === "side") return { dimensions, at: { x: 1, y: x } };
  return { dimensions, at: { x, y: 1 } };
};

/** SIZED maps the name of each agitator and mixer to how it draws for the width of its
 * pipe, inside the box it keeps. */
export const SIZED: Record<keyof typeof OLD | keyof typeof NEW, Custom.Sized> =
  record.map({ ...OLD, ...NEW }, (kept: Kept) => sized(kept[0], boxOf(kept)));

/** BUILTINS maps the name of each agitator and mixer to its spec, drawn for a pipe of
 * the default width. */
export const BUILTINS: Record<keyof typeof SIZED, schematic.symbol.Spec> = record.map(
  SIZED,
  (s: Custom.Sized) => s.draw(),
);

/** FIXED_ENDS holds the name of each agitator, which draws the flange where its pipe
 * meets it, so the pipe draws no ends there. */
export const FIXED_ENDS: ReadonlySet<string> = new Set(
  Object.keys(BUILTINS).filter((name) => name !== "rotary_mixer"),
);

/** NAMES maps the name of each agitator and mixer to its names. */
export const NAMES = {
  agitator: { name: "Pitched blade turbine", label: "Agitator" },
  propeller_agitator: { name: "Propeller", label: "Propeller agitator" },
  flat_blade_agitator: { name: "Flat blade turbine", label: "Flat blade turbine" },
  paddle_agitator: { name: "Paddle", label: "Paddle agitator" },
  cross_beam_agitator: { name: "Gate", label: "Gate agitator" },
  anchor_agitator: { name: "Anchor", label: "Anchor agitator" },
  helical_agitator: { name: "Helical ribbon", label: "Helical ribbon agitator" },
  sawtooth_disperser: { name: "Sawtooth disperser", label: "Disperser" },
  two_impeller_agitator: { name: "Two impellers", label: "Agitator" },
  side_entry_agitator: { name: "Side entry", label: "Side entry agitator" },
  rotary_mixer: { name: "Inline rotor stator", label: "Rotor stator mixer" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
