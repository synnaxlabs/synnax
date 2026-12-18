// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import type { bounds, xy } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { COIL_MIN_SCALE } from "@/schematic/assembly/geometry";

// The scale editor writes whole percentages. Round up to keep one full turn.
export const minimumScale = (config: schematic.ElementConfig): number | undefined =>
  config.variant === "symbol" &&
  config.spec.type === "builtin" &&
  config.spec.name === "immersion_coil"
    ? Math.ceil(COIL_MIN_SCALE * 100) / 100
    : undefined;

const SCALE_BOUNDS: bounds.Bounds = { lower: 5, upper: 1000 };
const SCALE_DRAG_SCALE: xy.Crude = { x: 0.75, y: 0.5 };

export const clampScale = (config: schematic.ElementConfig, scale: number): number => {
  const minimum = minimumScale(config);
  return minimum == null ? scale : Math.max(minimum, scale);
};

// The field accepts any scale that at least one selected symbol can take.
export const scaleBounds = (
  configs: Iterable<schematic.ElementConfig>,
): bounds.Bounds => {
  let lower: number | undefined;
  for (const config of configs) {
    if (!("scale" in config)) continue;
    const minimum = minimumScale(config);
    if (minimum == null) return SCALE_BOUNDS;
    const percent = Math.round(minimum * 100);
    lower = Math.min(lower ?? percent, percent);
  }
  return lower == null ? SCALE_BOUNDS : { ...SCALE_BOUNDS, lower };
};

interface ScaleProps extends Form.FieldProps<number> {
  config?: schematic.SymbolNodeConfig;
}

export const ScaleField = ({ config, ...props }: ScaleProps): ReactElement => (
  <Form.Field label="Scale" align="start" padHelpText={false} {...props}>
    {({ value, onChange }) => (
      <Input.Numeric
        dragScale={SCALE_DRAG_SCALE}
        bounds={config == null ? SCALE_BOUNDS : scaleBounds([config])}
        endContent="%"
        value={Math.round(value * 100)}
        onChange={(v) => onChange(parseFloat((v / 100).toFixed(2)))}
      />
    )}
  </Form.Field>
);
