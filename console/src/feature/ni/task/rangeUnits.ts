// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni } from "@synnaxlabs/client";
import type { closedBounds } from "@synnaxlabs/x";

import type {
  AIChannel,
  AIChannelType,
  AOChannel,
  AOChannelType,
  CIChannel,
  TemperatureUnits,
} from "@/feature/ni/task/types";

/** The units of a channel's range. */
export interface RangeUnits {
  /** The symbol the range shows. */
  units?: string;
  /** The mathjs unit a typed range converts to. */
  unit?: string;
}

const TEMPERATURE_UNIT_SYMBOLS = {
  DegC: "°C",
  DegF: "°F",
  Kelvins: "K",
  DegR: "°R",
} as const satisfies Record<TemperatureUnits, string>;

type MeasureUnits = Extract<AIChannel, { units: unknown }>["units"];

const MEASURE_UNIT_SYMBOLS = {
  ...TEMPERATURE_UNIT_SYMBOLS,
  g: "g",
  MetersPerSecondSquared: "m/s²",
  InchesPerSecondSquared: "in/s²",
  Coulombs: "C",
  PicoCoulombs: "pC",
  mVoltsPerVolt: "mV/V",
  VoltsPerVolt: "V/V",
  Newtons: "N",
  Pounds: "lb",
  KilogramForce: "kgf",
  PoundsPerSquareInch: "psi",
  Pascals: "Pa",
  Bar: "bar",
  NewtonMeters: "N·m",
  InchOunces: "in·oz",
  InchPounds: "in·lb",
  FootPounds: "ft·lb",
  MetersPerSecond: "m/s",
  InchesPerSecond: "in/s",
} as const satisfies Record<MeasureUnits, string>;

// The units of the range of each type that has no units field.
const AI_FIXED_UNIT_SYMBOLS: Partial<Record<AIChannelType, string>> = {
  ai_current: "A",
  ai_current_rms: "A",
  ai_freq_voltage: "Hz",
  ai_resistance: "Ω",
  ai_strain_gauge: "strain",
  ai_voltage: "V",
  ai_voltage_rms: "V",
  ai_voltage_with_excit: "V",
};

const AO_FIXED_UNIT_SYMBOLS: Partial<Record<AOChannelType, string>> = {
  ao_current: "A",
  ao_voltage: "V",
};

type CIUnits = Extract<CIChannel, { units: unknown }>["units"];

// The symbol and the mathjs unit of each counter units option. Ticks and RPM have no
// mathjs unit.
const CI_UNITS = {
  Hz: { units: "Hz", unit: "Hz" },
  Seconds: { units: "s", unit: "s" },
  Ticks: { units: "ticks" },
  "m/s": { units: "m/s", unit: "m/s" },
  "in/s": { units: "in/s", unit: "in/s" },
  RPM: { units: "RPM" },
  "Radians/s": { units: "rad/s", unit: "rad/s" },
  "Degrees/s": { units: "°/s", unit: "deg/s" },
  Meters: { units: "m", unit: "m" },
  Inches: { units: "in", unit: "in" },
  Degrees: { units: "°", unit: "deg" },
  Radians: { units: "rad", unit: "rad" },
} as const satisfies Record<CIUnits, RangeUnits>;

// A custom scale sets the range in its scaled units, which are free text.
const scaledUnits = (channel: AIChannel | AOChannel | CIChannel): RangeUnits | null =>
  "customScale" in channel && channel.customScale.type !== "none"
    ? { units: channel.customScale.scaledUnits }
    : null;

// Every fixed symbol but strain is a mathjs unit.
const fixedUnits = (units: string | undefined): RangeUnits => ({
  units,
  unit: units === "strain" ? undefined : units,
});

/** @returns the units of an analog input channel's range. */
export const aiRangeUnits = (channel: AIChannel): RangeUnits => {
  const scaled = scaledUnits(channel);
  if (scaled != null) return scaled;
  if ("units" in channel) return { units: MEASURE_UNIT_SYMBOLS[channel.units] };
  // DAQmx divides the reading by the excitation, so the range is a ratio.
  if (channel.type === "ai_voltage_with_excit" && channel.scaledByExcitation)
    return { units: "V/V" };
  return fixedUnits(AI_FIXED_UNIT_SYMBOLS[channel.type]);
};

/** @returns the units of an analog output channel's range. */
export const aoRangeUnits = (channel: AOChannel): RangeUnits =>
  scaledUnits(channel) ?? fixedUnits(AO_FIXED_UNIT_SYMBOLS[channel.type]);

/** @returns the units of a counter input channel's range. */
export const ciRangeUnits = (channel: CIChannel): RangeUnits => {
  // The range of a duty cycle channel is the frequency of the signal, which a custom
  // scale does not change.
  if (channel.type === "ci_duty_cycle") return CI_UNITS.Hz;
  const scaled = scaledUnits(channel);
  if (scaled != null) return scaled;
  if ("units" in channel) return CI_UNITS[channel.units];
  return {};
};

type RangesField =
  "aiCurrentRanges" | "aiVoltageRanges" | "aoCurrentRanges" | "aoVoltageRanges";

// The hardware field that lists the device ranges for each type.
const AI_DEVICE_RANGES: Partial<Record<AIChannelType, RangesField>> = {
  ai_current: "aiCurrentRanges",
  ai_voltage: "aiVoltageRanges",
};

const AO_DEVICE_RANGES: Partial<Record<AOChannelType, RangesField>> = {
  ao_current: "aoCurrentRanges",
  ao_voltage: "aoVoltageRanges",
};

const deviceRanges = (
  channel: AIChannel | AOChannel,
  field: RangesField | undefined,
  hardware: ni.device.Hardware | undefined,
): closedBounds.ClosedBounds[] =>
  field == null || hardware == null || scaledUnits(channel) != null
    ? []
    : hardware[field];

/**
 * @returns the ranges of the device that an analog input channel's range can take, or
 * none when a custom scale puts the range in its scaled units, or when an external
 * shunt sets the current range.
 */
export const aiDeviceRanges = (
  channel: AIChannel,
  hardware?: ni.device.Hardware,
): closedBounds.ClosedBounds[] =>
  channel.type === "ai_current" && channel.shuntResistorLoc === "External"
    ? []
    : deviceRanges(channel, AI_DEVICE_RANGES[channel.type], hardware);

/**
 * @returns the ranges of the device that an analog output channel's range can take, or
 * none when a custom scale puts the range in its scaled units.
 */
export const aoDeviceRanges = (
  channel: AOChannel,
  hardware?: ni.device.Hardware,
): closedBounds.ClosedBounds[] =>
  deviceRanges(channel, AO_DEVICE_RANGES[channel.type], hardware);
