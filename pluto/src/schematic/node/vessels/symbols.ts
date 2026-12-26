// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Custom } from "@/schematic/node/common/custom";
import crossJunction from "@/schematic/node/vessels/CrossJunction.svg?raw";
import { Cylinder } from "@/schematic/node/vessels/cylinder";
import { Tank } from "@/schematic/node/vessels/tank";
import tJunction from "@/schematic/node/vessels/TJunction.svg?raw";

export const REGISTRY = {
  cylinder: Cylinder.spec,
  tank: Tank.spec,
} as const satisfies Partial<Record<schematic.NodeConfigType, unknown>>;

const CROSS = Custom.createBuiltin({
  svg: crossJunction,
  handles: [
    { key: "1", position: { x: 0.038462, y: 0.5 }, orientation: "left" },
    { key: "2", position: { x: 0.961539, y: 0.5 }, orientation: "right" },
    { key: "3", position: { x: 0.5, y: 0.961539 }, orientation: "bottom" },
    { key: "4", position: { x: 0.5, y: 0.038462 }, orientation: "top" },
  ],
  ...Custom.SOLID_SHAPES,
});

const TEE = Custom.createBuiltin({
  svg: tJunction,
  handles: [
    { key: "1", position: { x: 0.038462, y: 0.214286 }, orientation: "left" },
    { key: "2", position: { x: 0.961538, y: 0.214286 }, orientation: "right" },
    { key: "3", position: { x: 0.5, y: 0.928571 }, orientation: "bottom" },
  ],
  ...Custom.SOLID_SHAPES,
});

/** DEFINITIONS holds each tee and junction by its name. Its node draws no label. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  block_tee: {
    name: "Block tee",
    label: "",
    spec: CROSS,
    ownEnds: true,
    junction: { body: "block" },
  },
  cross_junction: {
    name: "Cross junction",
    label: "",
    spec: CROSS,
    junction: {},
  },
  olet_tee: {
    name: "Olet tee",
    label: "",
    spec: TEE,
    ownEnds: true,
    junction: { body: "olet" },
  },
  t_junction: { name: "T junction", label: "", spec: TEE, junction: {} },
};
