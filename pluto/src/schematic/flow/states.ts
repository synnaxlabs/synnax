// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type CrudeDataType, DataType } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";

export const ACTIVE = Custom.createFamilyState("contact");
export const CONTENTS: schematic.symbol.EnumerationState = {
  type: "enumeration",
  key: "contents",
  name: "Contents",
  enumeration: "9378b5d6-2281-49e9-ba44-98eff63d2cec",
  default: 2,
  match: { type: "exact" },
};

/** The flow of a line. {@link showsState} says how it shows its channel. */
export const FLOW: schematic.symbol.NumberState = {
  type: "number",
  key: "flow",
  name: "Flow",
  bounds: { lower: 0, upper: 100 },
};

/** The rate of a pump. */
export const RATE: schematic.symbol.NumberState = {
  type: "number",
  key: "rate",
  name: "Rate",
  bounds: { lower: 0, upper: 100 },
};

/**
 * @returns whether a line shows a channel of the data type as on or off. A line shows
 * any other channel as a rate.
 */
export const showsState = (dataType: CrudeDataType): boolean =>
  DataType.BOOLEAN.equals(dataType) || DataType.UINT8.equals(dataType);

/** Returns the signed speed for a fraction of nominal flow. */
export const speed = (fraction: number, nominal = 66): number => {
  const magnitude = Math.min(Math.abs(fraction), 1.5);
  return !Number.isFinite(fraction) || magnitude < 0.05
    ? 0
    : Math.sign(fraction) * nominal * Math.sqrt(magnitude);
};
