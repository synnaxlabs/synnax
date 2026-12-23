// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { NotFoundError, type schematic } from "@synnaxlabs/client";

import { Capillary } from "@/schematic/edge/capillary";
import { Connection } from "@/schematic/edge/connection";
import { Data } from "@/schematic/edge/data";
import { Electric } from "@/schematic/edge/electric";
import { Hose } from "@/schematic/edge/hose";
import { Hydraulic } from "@/schematic/edge/hydraulic";
import { Jacketed } from "@/schematic/edge/jacketed";
import { Pipe } from "@/schematic/edge/pipe";
import { Pneumatic } from "@/schematic/edge/pneumatic";
import { Power } from "@/schematic/edge/power";
import type { Spec } from "@/schematic/edge/spec";
import { Vacuum } from "@/schematic/edge/vacuum";

export const REGISTRY = {
  pipe: Pipe.spec,
  vacuum: Vacuum.spec,
  power: Power.spec,
  electric: Electric.spec,
  jacketed: Jacketed.spec,
  hydraulic: Hydraulic.spec,
  pneumatic: Pneumatic.spec,
  data: Data.spec,
  connection: Connection.spec,
  hose: Hose.spec,
  capillary: Capillary.spec,
} as const satisfies Record<schematic.EdgeConfigType, unknown>;

export type Variant = schematic.EdgeConfigType;

export type Config = schematic.EdgeConfig;

/** Whether the config belongs to an edge variant rather than a node. */
export const isConfig = (config: schematic.ElementConfig): config is Config =>
  config.variant in REGISTRY;

export const resolveSpec = (variant: string): Spec<Variant, Config> => {
  const spec = REGISTRY[variant as Variant];
  if (spec == null) throw new NotFoundError(`Edge with variant ${variant} not found`);
  return spec;
};
