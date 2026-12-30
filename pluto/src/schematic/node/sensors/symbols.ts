// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";
import {
  defineMounted,
  defineProbe,
  differential,
  drawFixed,
} from "@/schematic/node/sensors/drawing";

/** DEFINITIONS holds each sensor by its name. A bubble's label is a tag as ISA 5.1
 * writes one for its host, and it sits on the bubble's face. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  instrument_bubble: {
    name: "Field bubble",
    label: "PT 101",
    spec: drawFixed("fieldBubble", "reading"),
    labelInside: true,
  },
  instrument_bubble_panel: {
    name: "Panel bubble",
    label: "PI 101",
    spec: drawFixed("panelBubble", "reading"),
    labelInside: true,
  },
  instrument_bubble_dcs: {
    name: "DCS bubble",
    label: "PIC 101",
    spec: drawFixed("dcsBubble", "reading"),
    labelInside: true,
  },
  instrument_bubble_computer: {
    name: "Computer bubble",
    label: "PY 101",
    spec: drawFixed("computerBubble", "reading"),
    labelInside: true,
  },
  instrument_bubble_sis: {
    name: "Safety bubble",
    label: "PZT 102",
    spec: drawFixed("sisBubble", "reading"),
    labelInside: true,
  },
  pressure_transmitter: {
    name: "Pressure",
    label: "Pressure transmitter",
    ...defineMounted("pressure", Part.INLINE, "reading"),
  },
  differential_pressure_transmitter: {
    name: "Differential pressure",
    label: "Differential pressure transmitter",
    ...differential(Part.INLINE),
    ownEnds: true,
  },
  temperature_transmitter: {
    name: "Temperature",
    label: "Temperature transmitter",
    ...defineProbe("temperature"),
  },
  level_transmitter: {
    name: "Level",
    label: "Level transmitter",
    ...defineMounted("level", [["1", "bottom"]], "reading"),
  },
  humidity_transmitter: {
    name: "Humidity",
    label: "Humidity transmitter",
    ...defineProbe("humidity"),
  },
  gas_analyzer: { name: "Gas analyzer", spec: drawFixed("analyzer", "reading") },
  process_switch: {
    name: "Process switch",
    ...defineMounted("process", Part.INLINE, "report"),
  },
  position_switch: { name: "Position switch", spec: drawFixed("proximity", "report") },
  gas_detector: { name: "Gas detector", spec: drawFixed("gas", "reading") },
  flame_detector: { name: "Flame detector", spec: drawFixed("flame", "reading") },
  load_cell: { name: "Load cell", spec: drawFixed("load", "reading") },
  strain_gauge: { name: "Strain gauge", spec: drawFixed("strain", "reading") },
  accelerometer: { name: "Accelerometer", spec: drawFixed("accel", "reading") },
  displacement_sensor: {
    name: "Displacement",
    label: "Displacement sensor",
    spec: drawFixed("lvdt", "reading"),
  },
  speed_sensor: {
    name: "Speed",
    label: "Speed sensor",
    spec: drawFixed("speed", "reading"),
  },
  torque_sensor: {
    name: "Torque",
    label: "Torque sensor",
    spec: drawFixed("torque", "reading"),
  },
  current_sensor: {
    name: "Current",
    label: "Current sensor",
    spec: drawFixed("current", "reading"),
  },
  voltage_sensor: {
    name: "Voltage",
    label: "Voltage sensor",
    spec: drawFixed("voltage", "reading"),
  },
};
