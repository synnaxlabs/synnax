// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import { type KindName, sized } from "@/schematic/node/pumps/drawing";

/**
 * PUMPS maps the name of each built-in pump to the kind it draws, and the size of the
 * square box it had before pumps drew from code, in the units of its drawing.
 */
const PUMPS = {
  cavity_pump: ["cavity", 64],
  centrifugal_compressor: ["centrifugal", 66],
  compressor: ["axial", 66],
  diaphragm_pump: ["diaphragm", 64],
  ejection_pump: ["ejector", 64],
  ejector_compressor: ["ejector", 66],
  liquid_ring_compressor: ["liquidRing", 66],
  piston_pump: ["piston", 64],
  pump: ["centrifugal", 64],
  roller_vane_compressor: ["vane", 66],
  screw_pump: ["screw", 64],
  turbo_compressor: ["turbo", 66],
  vacuum_pump: ["turbo", 64],
} as const satisfies Record<string, readonly [kind: KindName, frame: number]>;

/** SIZED maps the name of each pump to how it draws for the width of its pipe. */
export const SIZED: Record<string, Custom.Sized> = Object.fromEntries(
  Object.entries(PUMPS).map(([name, [kind, frame]]) => [name, sized(kind, frame)]),
);

/** BUILTINS maps the name of each built-in symbol to its spec, drawn for a pipe of the
 * default width. */
export const BUILTINS: Record<string, schematic.symbol.Spec> = Object.fromEntries(
  Object.entries(SIZED).map(([name, s]) => [name, s.draw()]),
);

/** NAMES maps the name of each built-in symbol to its names. */
export const NAMES = {
  cavity_pump: { name: "Cavity", label: "Cavity pump" },
  centrifugal_compressor: {
    name: "Centrifugal compressor",
    label: "Centrifugal compressor",
  },
  compressor: { name: "Compressor", label: "Compressor" },
  diaphragm_pump: { name: "Diaphragm pump", label: "Diaphragm pump" },
  ejection_pump: { name: "Ejection", label: "Ejection pump" },
  ejector_compressor: { name: "Ejector compressor", label: "Ejector compressor" },
  liquid_ring_compressor: {
    name: "Liquid ring compressor",
    label: "Liquid ring compressor",
  },
  piston_pump: { name: "Piston", label: "Piston pump" },
  pump: { name: "Pump", label: "Pump" },
  roller_vane_compressor: {
    name: "Roller vane compressor",
    label: "Roller vane compressor",
  },
  screw_pump: { name: "Screw", label: "Screw pump" },
  turbo_compressor: { name: "Turbo compressor", label: "Turbo compressor" },
  vacuum_pump: { name: "Vacuum", label: "Vacuum pump" },
} as const satisfies Record<keyof typeof PUMPS, Names>;
