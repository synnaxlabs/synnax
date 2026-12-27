// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { bounds } from "@synnaxlabs/x";

import { definitionOf } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import {
  type Dimension,
  type DimensionKey,
  dimensionsOf,
} from "@/schematic/node/symbol/dimensions";
import { Tank } from "@/schematic/node/vessels/tank";

type Field = Custom.Setting | "jacketCoverage";

export interface Measurement {
  key: string;
  config: schematic.SymbolNodeConfig | schematic.TankNodeConfig;
  field: Field;
  label: string;
  section: string;
  value: number;
  scale: number;
  limits: bounds.Bounds;
  grip?: Dimension;
  fitted?: schematic.SymbolNodeConfig;
  unit?: "px" | "%";
}

const SECTIONS: Record<DimensionKey, string> = {
  shaftLength: "Agitator",
  impellerDiameter: "Agitator",
  impellerSpacing: "Agitator",
  impellerHeight: "Agitator",
  mountingHeight: "Sensor",
  portSpacing: "Sensor",
  probeDepth: "Probe",
  stackHeight: "Stack",
  coilDepth: "Coil",
  coilSpan: "Coil",
};

export const measurementsOf = (
  configs: ReadonlyMap<string, schematic.ElementConfig>,
  tubesOf: (node: string) => ReadonlyMap<string, number>,
): Measurement[] => {
  const result: Measurement[] = [];
  for (const [key, config] of configs) {
    if (Tank.isJacket(config))
      result.push({
        key,
        config,
        field: "jacketCoverage",
        label: "Coverage",
        section: "Jacket",
        value: config.jacketCoverage,
        scale: 1,
        limits: { lower: 10, upper: 100 },
        unit: "%",
      });
    if (config.variant !== "symbol") continue;
    const winding = definitionOf(config.spec)?.winding?.(config);
    if (winding != null) {
      const { turns, tubeSize, maxTurns, maxTubeSize } = winding;
      // Editing a coil accepts the size shown. A change of scale alone preserves
      // the requested settings, so growing it again restores them.
      const fitted = {
        ...config,
        ...(config.turns == null && turns === 4 ? {} : { turns }),
        ...(config.tubeSize == null && tubeSize === 1 ? {} : { tubeSize }),
      };
      const coil = { key, config, fitted, section: "Coil", scale: 1 };
      result.push(
        {
          ...coil,
          field: "turns",
          label: "Turns",
          value: turns,
          limits: { lower: 1, upper: maxTurns },
        },
        {
          ...coil,
          field: "tubeSize",
          label: "Tube size",
          value: tubeSize,
          limits: { lower: 1, upper: maxTubeSize },
        },
      );
    }
    const scale = Primitive.resolveScale(config.scale);
    for (const grip of dimensionsOf(config, tubesOf(key))) {
      const { min, max, label, value } = grip;
      // Round inward in canvas pixels. Scaling a limit back to pixels can leave
      // a whole value just above or below an integer.
      const limits = {
        lower: Math.ceil(min * scale - 1e-9),
        upper: Math.floor(max * scale + 1e-9),
      };
      if (limits.lower > limits.upper) continue;
      // A saved probe without a depth can extend past its pipe. Show its actual
      // tip until the first edit. Only rounding may push a legal length outside.
      const pixels = Math.round(value * scale);
      result.push({
        key,
        config,
        grip,
        label,
        scale,
        field: grip.key,
        section: SECTIONS[grip.key],
        value: value < min || value > max ? pixels : bounds.clamp(limits, pixels),
        limits,
        unit: "px",
      });
    }
  }
  return result;
};

interface Change {
  updates: schematic.SetChangedArgs[];
  value: number;
}

export type Edit = (value: number, relative: boolean) => Change;

// Intersect legal travel with the distance the pointer has covered. When a tip
// starts outside its pipe, it stays put until the pointer reaches the pipe.
const dragDelta = (travel: bounds.Bounds, delta: number): number => {
  const lower = Math.max(travel.lower, Math.min(0, delta));
  const upper = Math.min(travel.upper, Math.max(0, delta));
  if (lower > upper) return 0;
  return delta < 0 ? lower : upper;
};

// A drag stops at the first limit so differences survive. It measures from the
// start but patches from the last move, even when crossing the starting point.
export const beginEdit = (targets: Measurement[]): Edit => {
  const previous = targets.map((t) => t.config);
  const travel = bounds.intersection(
    targets.map(({ limits, value }) => ({
      lower: limits.lower - value,
      upper: limits.upper - value,
    })),
  );
  return (input, relative) => {
    const rounded = Math.round(input);
    const value = relative ? dragDelta(travel, rounded) : rounded;
    const updates = targets.map(
      ({ key, config, fitted, field, grip, limits, scale, value: from }, i) => {
        const base = previous[i];
        const units = bounds.clamp(limits, relative ? from + value : value) / scale;
        // Division can put an exact pixel limit just outside the stored bounds.
        const adjusted =
          grip == null ? units : Math.max(grip.min, Math.min(grip.max, units));
        const next =
          relative && value === 0
            ? config
            : { ...(fitted ?? config), [field]: adjusted };
        previous[i] = next;
        return { key, base, next };
      },
    );
    return { value, updates };
  };
};
