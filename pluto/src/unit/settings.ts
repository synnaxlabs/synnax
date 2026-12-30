// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type bounds, type color, unit } from "@synnaxlabs/x";

/** The parts of a config that hold a unit and the numbers that a person set in it. */
export interface Settings {
  /** The unit that a person picked or typed, or empty to follow the channel. */
  units?: string;
  bounds?: bounds.Bounds;
  redline?: color.Scale;
}

/**
 * @param recorded - the unit of the channel, or empty for none.
 * @param units - the unit of a config, or empty to follow the channel.
 * @returns the unit that the numbers beside units are in. Text that converts nothing,
 * such as "of max", is only a suffix, so those numbers are in the unit of the channel.
 */
const unitOf = (recorded: string, units: string): string => {
  const { conversion, mismatched } = unit.show(recorded, units);
  return conversion != null || mismatched ? units : recorded;
};

/**
 * @param recorded - the unit of the channel, or empty for none.
 * @param units - the next unit, or empty to follow the channel.
 * @returns settings in units, with each number at the same quantity as before.
 */
export const change = <S extends Settings>(
  settings: S,
  recorded: string,
  units: string,
): S => {
  const next = { ...settings, units };
  const from = unitOf(recorded, settings.units ?? "");
  const to = unitOf(recorded, units);
  if (unit.normalize(from) === unit.normalize(to)) return next;
  const conversion = unit.Conversion.between(from, to);
  if (conversion == null) return next;
  if (settings.bounds != null) {
    const { lower, upper } = settings.bounds;
    next.bounds = {
      lower: conversion.setting(lower),
      upper: conversion.setting(upper),
    };
  }
  if (settings.redline != null)
    next.redline = {
      ...settings.redline,
      bands: settings.redline.bands.map((b) => ({
        ...b,
        threshold: conversion.setting(b.threshold),
      })),
    };
  return next;
};
