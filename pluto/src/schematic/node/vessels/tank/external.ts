// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Spec } from "@/schematic/node/spec";
import { INSIDE } from "@/schematic/node/vessels/tank/display";
import { TankForm } from "@/schematic/node/vessels/tank/Form";
import { Preview, Symbol } from "@/schematic/node/vessels/tank/Symbol";

export {
  readoutStart,
  showsReadout,
  showsScale,
} from "@/schematic/node/vessels/tank/display";
export {
  isJacket,
  JACKET_GAP,
  type JacketConfig,
  jacketOf,
} from "@/schematic/node/vessels/tank/jacket";
export {
  add,
  clearance,
  outlineOf,
  placed,
  pointOf,
  release,
  type Spot,
  spot,
} from "@/schematic/node/vessels/tank/nozzles";

export const spec: Spec<"tank", schematic.TankNodeConfig> = {
  key: "tank",
  name: "Tank",
  Form: TankForm,
  Node: Symbol,
  Preview,
  zIndex: 2,
  needsPosition: true,
  inside: INSIDE,
};
