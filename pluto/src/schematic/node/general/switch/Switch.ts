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
import svg from "@/schematic/node/general/switch/Switch.svg?raw";

const ON = Custom.whenActive(1);

// The track fills while on, and the far knob takes the place of the near one.
export const SYMBOL: schematic.symbol.Spec = Custom.createBuiltin({
  family: "switch",
  svg,
  outline: {
    path: "M9.375 0h18.75a9.375 9.375 0 0 1 0 18.75h-18.75a9.375 9.375 0 0 1 0 -18.75Z",
    at: { x: 0, y: 0 },
    selectors: [".pluto-switch-symbol__track"],
  },
  handles: [
    { key: "1", position: { x: 0, y: 0.5 }, orientation: "left" },
    { key: "2", position: { x: 1, y: 0.5 }, orientation: "right" },
  ],
  parts: [
    { key: "track", name: "Track", selectors: [".pluto-switch-symbol__track"] },
    { key: "knob-off", name: "Knob off", selectors: [".pluto-switch-symbol__knob"] },
    { key: "knob-on", name: "Knob on", selectors: [".pluto-switch-symbol__knob-on"] },
  ],
  looks: [
    Custom.STROKE_LOOK,
    Custom.createFillLook(1, "track"),
    { key: "knob-off", part: "knob-off", when: ON, hidden: true },
    { key: "knob-on", part: "knob-on", hidden: true },
    {
      key: "knob-on-shown",
      part: "knob-on",
      when: ON,
      hidden: false,
      fill: { type: "contrast", state: Custom.ACTIVE },
    },
  ],
});
