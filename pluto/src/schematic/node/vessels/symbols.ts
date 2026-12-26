// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Custom } from "@/schematic/node/common/custom";
import { CrossJunction } from "@/schematic/node/vessels/crossJunction";
import { Cylinder } from "@/schematic/node/vessels/cylinder";
import { Tank } from "@/schematic/node/vessels/tank";
import { TJunction } from "@/schematic/node/vessels/tJunction";

export const REGISTRY = {
  cylinder: Cylinder.spec,
  tank: Tank.spec,
} as const satisfies Partial<Record<schematic.NodeConfigType, unknown>>;

/** DEFINITIONS holds each tee and junction by its name. Its node draws no label. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  block_tee: {
    name: "Block tee",
    label: "",
    spec: CrossJunction.SYMBOL,
    ownEnds: true,
    junction: { body: "block" },
  },
  cross_junction: {
    name: "Cross junction",
    label: "",
    spec: CrossJunction.SYMBOL,
    junction: {},
  },
  olet_tee: {
    name: "Olet tee",
    label: "",
    spec: TJunction.SYMBOL,
    ownEnds: true,
    junction: { body: "olet" },
  },
  t_junction: { name: "T junction", label: "", spec: TJunction.SYMBOL, junction: {} },
};
