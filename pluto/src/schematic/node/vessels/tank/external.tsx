// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Scale } from "@/schematic/node/common/scale";
import type { Spec } from "@/schematic/node/spec";
import { TankForm } from "@/schematic/node/vessels/tank/Form";
import { Preview, Symbol } from "@/schematic/node/vessels/tank/Symbol";

export { TankForm as Form } from "@/schematic/node/vessels/tank/Form";
export {
  add,
  clearance,
  release,
  type Spot,
  spot,
} from "@/schematic/node/vessels/tank/nozzles";
export { Tank as Primitive } from "@/schematic/node/vessels/tank/Primitive";

export const spec: Spec<"tank", schematic.TankNodeConfig> = {
  key: "tank",
  name: "Tank",
  Form: (props) => <TankForm {...props} showFillTab />,
  Node: Symbol,
  Preview,
  zIndex: 2,
  needsPosition: true,
  colorFallbacks: Scale.colorFallbacks,
  labelInside: true,
};
