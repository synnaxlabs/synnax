// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { record } from "@synnaxlabs/x";

import type { Names } from "@/schematic/node/builtins";
import type { Custom } from "@/schematic/node/common/custom";
import { Primitive } from "@/schematic/node/common/primitive";
import { draw, type KindName } from "@/schematic/node/controls/drawing";

/** KINDS maps the name of each control device to the kind it draws, in the order of
 * the board: hardware, then safety devices. */
const KINDS = {
  daq_chassis: "chassis",
  daq_module: "module",
  plc: "plc",
  remote_io: "remote",
  network_switch: "network",
  computer: "computer",
  emergency_stop: "estop",
  interlock: "interlock",
  stack_light: "stack",
  light: "light",
  beacon: "beacon",
  horn: "horn",
  arm_switch: "arm",
  safety_controller: "safety",
  guard_switch: "guard",
} as const satisfies Record<string, KindName>;

/** BUILTINS maps the name of each control device to its spec. */
export const BUILTINS: Record<keyof typeof KINDS, schematic.symbol.Spec> = record.map(
  KINDS,
  (kind: KindName) => draw(kind),
);

/** LIGHT is the box the light had before it drew as a tier of a stack light, in the
 * units of built-in drawings. */
const LIGHT = 64;

const px = (units: number): number =>
  Math.round(units * Primitive.BASE_SCALE * 100) / 100;

/** SIZED maps the light, which drew before this family, to how it draws inside the
 * box it had then, centered on the box. */
export const SIZED: Record<"light", Custom.Sized> = {
  light: {
    frame: { dimensions: { width: px(LIGHT), height: px(LIGHT) } },
    draw: () => BUILTINS.light,
  },
};

/** NAMES maps the name of each control device to its names. */
export const NAMES = {
  daq_chassis: { name: "DAQ chassis", label: "DAQ chassis" },
  daq_module: { name: "DAQ module", label: "DAQ module" },
  plc: { name: "PLC", label: "PLC" },
  remote_io: { name: "Remote I/O", label: "Remote I/O node" },
  network_switch: { name: "Network switch", label: "Network switch" },
  computer: { name: "Computer", label: "Computer" },
  emergency_stop: { name: "Emergency stop", label: "Emergency stop" },
  interlock: { name: "Interlock", label: "Interlock" },
  stack_light: { name: "Stack light", label: "Stack light" },
  light: { name: "Light", label: "Light" },
  beacon: { name: "Beacon", label: "Beacon" },
  horn: { name: "Horn", label: "Horn" },
  arm_switch: { name: "Arm switch", label: "Arm switch" },
  safety_controller: { name: "Safety controller", label: "Safety controller" },
  guard_switch: { name: "Guard switch", label: "Guard switch" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
