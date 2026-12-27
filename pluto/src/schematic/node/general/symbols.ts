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
import { Box } from "@/schematic/node/general/box";
import { Button } from "@/schematic/node/general/button";
import { Circle } from "@/schematic/node/general/circle";
import { Gauge } from "@/schematic/node/general/gauge";
import { Input } from "@/schematic/node/general/input";
import { Line } from "@/schematic/node/general/line";
import { OffPageReference } from "@/schematic/node/general/offPageReference";
import { Polygon } from "@/schematic/node/general/polygon";
import { Readout } from "@/schematic/node/general/readout";
import { Scale } from "@/schematic/node/general/scale";
import { Select } from "@/schematic/node/general/select";
import { Setpoint } from "@/schematic/node/general/setpoint";
import { SYMBOL as SWITCH } from "@/schematic/node/general/switch/Switch";
import { TextBox } from "@/schematic/node/general/textBox";

export const REGISTRY = {
  box: Box.spec,
  button: Button.spec,
  circle: Circle.spec,
  gauge: Gauge.spec,
  input: Input.spec,
  line: Line.spec,
  off_page_reference: OffPageReference.spec,
  polygon: Polygon.spec,
  readout: Readout.spec,
  scale: Scale.spec,
  select: Select.spec,
  setpoint: Setpoint.spec,
  text_box: TextBox.spec,
} as const satisfies Partial<Record<schematic.NodeConfigType, unknown>>;

/** DEFINITIONS holds each built-in general symbol by its name. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  switch: { name: "Switch", spec: SWITCH },
};
