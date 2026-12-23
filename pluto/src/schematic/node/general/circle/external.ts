// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";

import { Label } from "@/schematic/node/common/label";
import { CircleForm } from "@/schematic/node/general/circle/Form";
import { radiusOfWidth } from "@/schematic/node/general/circle/Primitive";
import { Symbol } from "@/schematic/node/general/circle/Symbol";
import type { Spec } from "@/schematic/node/spec";

const NAME = "Circle";

export const spec: Spec<"circle", schematic.CircleNodeConfig> = {
  key: "circle",
  name: NAME,
  Form: CircleForm,
  Node: Label.createLabeled<schematic.CircleNodeConfig>(Symbol, {
    grid: { allowRotate: false, keepAspectRatio: true },
    resizeValue: ({ radius }) => ({ label: "Radius", value: radius }),
    onResize: ({ width }, { strokeWidth }) => ({
      radius: radiusOfWidth(width, strokeWidth),
    }),
  }),
  Preview: Component.removeProps(Symbol, ["clickable"]),
  zIndex: 2,
};
