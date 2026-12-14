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
import { CrossJunction } from "@/schematic/node/vessels/crossJunction";
import { Cylinder } from "@/schematic/node/vessels/cylinder";
import { Tank } from "@/schematic/node/vessels/tank";
import { TJunction } from "@/schematic/node/vessels/tJunction";

export const REGISTRY = {
  cylinder: Cylinder.spec,
  tank: Tank.spec,
} as const satisfies Partial<Record<schematic.NodeConfigType, unknown>>;

/** BUILTINS maps the name of each built-in vessel symbol to its spec. */
export const BUILTINS = {
  block_tee: CrossJunction.SYMBOL,
  cross_junction: CrossJunction.SYMBOL,
  olet_tee: TJunction.SYMBOL,
  t_junction: TJunction.SYMBOL,
} as const satisfies Record<string, schematic.symbol.Spec>;

/** TeeBody is what a tee draws over its joint in place of an ends look. */
export type TeeBody = "olet" | "block";

/** TEE_BODIES maps the name of each built-in tee that draws a body to that body. */
export const TEE_BODIES: ReadonlyMap<string, TeeBody> = new Map(
  Object.entries({
    block_tee: "block",
    olet_tee: "olet",
  } as const satisfies Partial<Record<keyof typeof BUILTINS, TeeBody>>),
);

/** NAMES maps the name of each built-in vessel symbol to its names. */
export const NAMES = {
  block_tee: { name: "Block tee", label: "" },
  cross_junction: { name: "Cross junction", label: "" },
  olet_tee: { name: "Olet tee", label: "" },
  t_junction: { name: "T junction", label: "" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
