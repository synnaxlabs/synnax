// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { sized } from "@/schematic/node/pumps/drawing";

/** DEFINITIONS holds each pump by its name. Each keeps the size of the square box it
 * had before pumps drew from code, in the units of its drawing. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  cavity_pump: { name: "Cavity", label: "Cavity pump", ...sized("cavity", 64) },
  centrifugal_compressor: {
    name: "Centrifugal compressor",
    ...sized("centrifugal", 66),
  },
  compressor: { name: "Compressor", ...sized("axial", 66) },
  diaphragm_pump: { name: "Diaphragm pump", ...sized("diaphragm", 64) },
  ejection_pump: { name: "Ejection", label: "Ejection pump", ...sized("ejector", 64) },
  ejector_compressor: { name: "Ejector compressor", ...sized("ejector", 66) },
  liquid_ring_compressor: {
    name: "Liquid ring compressor",
    ...sized("liquidRing", 66),
  },
  piston_pump: { name: "Piston", label: "Piston pump", ...sized("piston", 64) },
  pump: { name: "Pump", ...sized("centrifugal", 64) },
  roller_vane_compressor: { name: "Roller vane compressor", ...sized("vane", 66) },
  screw_pump: { name: "Screw", label: "Screw pump", ...sized("screw", 64) },
  turbo_compressor: { name: "Turbo compressor", ...sized("turbo", 66) },
  vacuum_pump: { name: "Vacuum", label: "Vacuum pump", ...sized("turbo", 64) },
};
