// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";
import { draw } from "@/schematic/node/controls/drawing";

/** LIGHT is the box the light had before it drew as a tier of a stack light. */
const LIGHT: Custom.Frame = {
  dimensions: { width: Sketch.px(64), height: Sketch.px(64) },
};

/** DEFINITIONS holds each control device by its name, in the order of the board:
 * hardware, then safety devices. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  daq_chassis: { name: "DAQ chassis", spec: draw("chassis") },
  daq_module: { name: "DAQ module", spec: draw("module") },
  plc: { name: "PLC", spec: draw("plc") },
  remote_io: { name: "Remote I/O", label: "Remote I/O node", spec: draw("remote") },
  network_switch: { name: "Network switch", spec: draw("network") },
  computer: { name: "Computer", spec: draw("computer") },
  emergency_stop: { name: "Emergency stop", spec: draw("estop") },
  interlock: { name: "Interlock", spec: draw("interlock") },
  stack_light: { name: "Stack light", spec: draw("stack") },
  light: { name: "Light", spec: draw("light"), frame: LIGHT },
  beacon: { name: "Beacon", spec: draw("beacon") },
  horn: { name: "Horn", spec: draw("horn") },
  arm_switch: { name: "Arm switch", spec: draw("arm") },
  safety_controller: { name: "Safety controller", spec: draw("safety") },
  guard_switch: { name: "Guard switch", spec: draw("guard") },
};
