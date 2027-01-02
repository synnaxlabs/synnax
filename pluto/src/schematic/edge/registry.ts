// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, schematic } from "@synnaxlabs/client";

import { Segmented } from "@/schematic/edge/common/segmented";
import type { Spec } from "@/schematic/edge/spec";
import { strokeFallbackOf, VARIANTS } from "@/schematic/edge/variants";

export type Variant = schematic.EdgeConfigType;

export type Config<V extends Variant = Variant> = Extract<
  schematic.EdgeConfig,
  { variant: V }
>;

const create = <V extends Variant>(variant: V): Spec<V, Config<V>> => ({
  ...VARIANTS[variant],
  key: variant,
  configZ: schematic.EDGE_CONFIG_SCHEMAS[variant],
  defaultConfig: () => schematic.EDGE_CONFIG_SCHEMAS[variant].parse({ variant }),
  Edge: Segmented.Edge,
  Form: Segmented.Form,
  colorFallbacks: { strokeColor: strokeFallbackOf(variant) },
});

export const REGISTRY = {
  pipe: create("pipe"),
  vacuum: create("vacuum"),
  power: create("power"),
  electric: create("electric"),
  jacketed: create("jacketed"),
  hydraulic: create("hydraulic"),
  pneumatic: create("pneumatic"),
  data: create("data"),
  connection: create("connection"),
  hose: create("hose"),
  capillary: create("capillary"),
} as const satisfies Record<Variant, unknown>;

/** Whether the config belongs to an edge variant rather than a node. */
export const isConfig = (config: schematic.ElementConfig): config is Config =>
  config.variant in REGISTRY;

export const resolveSpec = (variant: string): Spec<Variant, Config> => {
  const spec = REGISTRY[variant as Variant];
  if (spec == null) throw new NotFoundError(`Edge with variant ${variant} not found`);
  return spec;
};
