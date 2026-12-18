// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, rack, type task } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { closedBounds } from "@synnaxlabs/x";
import * as z from "zod";

import { Task } from "@/platform/task";

export const PREFIX = rack.integrationZ.enum.ni;

export type Units = ni.Units;
export type AccelUnits = ni.AccelUnits;
export type AccelSensitivityUnits = ni.AccelSensitivityUnits;
export type AccelChargeSensitivityUnits = ni.AccelChargeSensitivityUnits;
export type ChargeUnits = ni.ChargeUnits;
export type ForceUnits = ni.ForceUnits;
export type ElectricalUnits = ni.ElectricalUnits;
export type ShuntResistorLoc = ni.ShuntResistorLocation;
export type PressureUnits = ni.PressureUnits;
export type TemperatureUnits = ni.TemperatureUnits;
export type TorqueUnits = ni.TorqueUnits;
export type VelocityUnits = ni.VelocityUnits;
export type VelocitySensitivityUnits = ni.VelocitySensitivityUnits;
export type BridgeConfig = ni.BridgeConfig;
export type ExcitationSource = ni.ExcitationSource;
export type ForceSensitivityUnits = ni.ForceSensitivityUnits;
export type ResistanceConfig = ni.ResistanceConfig;
export type RTDType = ni.RTDType;
export type StrainConfig = ni.StrainConfig;
export type TerminalConfig = ni.device.TerminalConfig;

export const TERMINAL_CONFIGS = ni.device.TERMINAL_CONFIGS;

export const TERMINAL_CONFIG_NAMES = {
  RSE: "Referenced single ended",
  NRSE: "Non-referenced single ended",
  Diff: "Differential",
  PseudoDiff: "Pseudo-Differential",
  Cfg_Default: "Default",
} as const satisfies Record<TerminalConfig, string>;
export type ThermocoupleType = ni.ThermocoupleType;

export type WaveType = ni.WaveType;

export type Scale = ni.Scale;
export type ScaleType = ni.ScaleType;
export type CJC = ni.CJC;
export type CJCType = ni.CJCType;

// Cross-field scale validation is not generated; re-attach it to the map and table
// scale schemas the Console exposes.
const mapScaleZ = ni.mapScaleZ
  .refine(({ preScaledMin, preScaledMax }) => preScaledMin < preScaledMax, {
    message: "Pre-scaled min must be less than pre-scaled max",
    path: ["preScaledMin"],
  })
  .refine(({ scaledMin, scaledMax }) => scaledMin < scaledMax, {
    message: "Scaled min must be less than scaled max",
    path: ["scaledMin"],
  });

const tableScaleZ = ni.tableScaleZ
  .check(({ value, issues }) => {
    const { preScaledVals, scaledVals } = value;
    if (preScaledVals.length !== scaledVals.length) {
      const code = "custom";
      const message = "Pre-scaled and scaled values must have the same length";
      issues.push({
        continue: true,
        path: ["preScaledVals"],
        code,
        message,
        input: value,
      });
      issues.push({
        continue: true,
        path: ["scaledVals"],
        code,
        message,
        input: value,
      });
    }
  })
  .check(({ value, issues }) => {
    const { preScaledVals } = value;
    if (preScaledVals.length === 0) return;
    let lastVal = preScaledVals[0];
    for (let i = 1; i < preScaledVals.length; i++) {
      if (preScaledVals[i] <= lastVal)
        issues.push({
          continue: true,
          code: "custom",
          message: "Pre-scaled values must be monotonically increasing",
          path: ["preScaledVals"],
          input: value,
        });
      lastVal = preScaledVals[i];
    }
  });

const polynomialScaleZ = ni.polynomialScaleZ.refine(
  ({ reverseCoeffs }) => reverseCoeffs.length > 0,
  { message: "Reverse coefficients are required", path: ["reverseCoeffs"] },
);

export const SCALE_SCHEMAS = {
  ...ni.SCALE_SCHEMAS,
  map: mapScaleZ,
  polynomial: polynomialScaleZ,
  table: tableScaleZ,
} as Record<ScaleType, z.ZodType<Scale>>;

export const createScale = (type: ScaleType): Scale =>
  (ni.SCALE_SCHEMAS as Record<ScaleType, z.ZodType<Scale>>)[type].parse({ type });

const validateScales = ({
  value: channels,
  issues,
}: z.core.ParsePayload<Array<AIChannel | AOChannel | CIChannel>>) =>
  channels.forEach((channel, i) => {
    if (!("customScale" in channel)) return;
    const { customScale } = channel;
    const result = SCALE_SCHEMAS[customScale.type].safeParse(customScale);
    result.error?.issues.forEach(({ message, path }) =>
      issues.push({
        code: "custom",
        message,
        continue: true,
        path: [i, "customScale", ...path],
        input: channels,
      }),
    );
  });

export type AIChannel = ni.AIChannel;
export type AIChannelType = ni.device.AIChannelType;
export const AI_CHANNEL_SCHEMAS = ni.AI_CHANNEL_SCHEMAS;

const widest = (
  ranges: closedBounds.ClosedBounds[],
): closedBounds.ClosedBounds | undefined =>
  ranges.reduce<closedBounds.ClosedBounds | undefined>(
    (w, r) => (w == null || closedBounds.span(r) > closedBounds.span(w) ? r : w),
    undefined,
  );

type TemperatureChannel = Extract<
  AIChannel,
  { type: "ai_rtd" | "ai_thermistor_iex" | "ai_thermistor_vex" | "ai_thermocouple" }
>;

const TEMPERATURE_TYPES: ReadonlySet<AIChannelType> = new Set<
  TemperatureChannel["type"]
>(["ai_rtd", "ai_thermistor_iex", "ai_thermistor_vex", "ai_thermocouple"]);

const isTemperature = (channel: AIChannel): channel is TemperatureChannel =>
  TEMPERATURE_TYPES.has(channel.type);

// NI's own default for a temperature channel, 0 to 100 °C, in each unit.
const TEMPERATURE_RANGES: Record<ni.TemperatureUnits, closedBounds.ClosedBounds> = {
  DegC: { lower: 0, upper: 100 },
  DegF: { lower: 32, upper: 212 },
  Kelvins: { lower: 273.15, upper: 373.15 },
  DegR: { lower: 491.67, upper: 671.67 },
};

/**
 * The range a channel takes when it switches from the previous type: the widest
 * current range for a current channel, and 0 to 100 °C in its units for a channel that
 * starts to measure temperature. Undefined when the channel keeps its range.
 */
export const defaultAIRange = (
  previous: AIChannelType,
  channel: AIChannel,
  hardware?: ni.device.Hardware,
): closedBounds.ClosedBounds | undefined => {
  if (channel.type === "ai_current") return widest(hardware?.aiCurrentRanges ?? []);
  if (!isTemperature(channel) || TEMPERATURE_TYPES.has(previous)) return undefined;
  return TEMPERATURE_RANGES[channel.units];
};

// Most NI voltage inputs have a ±10 V range.
const VOLTAGE_RANGE: closedBounds.ClosedBounds = { lower: -10, upper: 10 };

/**
 * The range a new voltage input takes: the widest voltage range of the device, or ±10
 * V when the device reports none.
 */
export const defaultAIVoltageRange = (
  hardware?: ni.device.Hardware,
): closedBounds.ClosedBounds =>
  widest(hardware?.aiVoltageRanges ?? []) ?? VOLTAGE_RANGE;

export const createAIChannel = (type: AIChannelType = "ai_voltage"): AIChannel =>
  ni.AI_CHANNEL_SCHEMAS[type].parse({ type });

export const AI_CHANNEL_TYPE_NAMES: Record<AIChannelType, string> = {
  ai_accel: "Accelerometer",
  ai_accel_4_wire_dc_voltage: "Accelerometer 4-wire DC voltage",
  ai_accel_charge: "Accelerometer charge",
  ai_bridge: "Bridge",
  ai_charge: "Charge",
  ai_current: "Current",
  ai_current_rms: "Current RMS",
  ai_force_bridge_polynomial: "Force bridge polynomial",
  ai_force_bridge_table: "Force bridge table",
  ai_force_bridge_two_point_lin: "Force bridge two-point linear",
  ai_force_iepe: "Force IEPE",
  ai_freq_voltage: "Frequency voltage",
  ai_microphone: "Microphone",
  ai_pressure_bridge_polynomial: "Pressure bridge polynomial",
  ai_pressure_bridge_table: "Pressure bridge table",
  ai_pressure_bridge_two_point_lin: "Pressure bridge two-point linear",
  ai_resistance: "Resistance",
  ai_rtd: "RTD",
  ai_strain_gauge: "Strain gauge",
  ai_temp_builtin: "Temperature built-in sensor",
  ai_thermistor_iex: "Thermistor current excitation",
  ai_thermistor_vex: "Thermistor voltage excitation",
  ai_thermocouple: "Thermocouple",
  ai_torque_bridge_polynomial: "Torque bridge polynomial",
  ai_torque_bridge_table: "Torque bridge table",
  ai_torque_bridge_two_point_lin: "Torque bridge two-point linear",
  ai_velocity_iepe: "Velocity IEPE",
  ai_voltage: "Voltage",
  ai_voltage_rms: "Voltage RMS",
  ai_voltage_with_excit: "Voltage with excitation",
};

// Types without a dedicated icon reuse their measurement category's icon.
export const AI_CHANNEL_TYPE_ICONS: Record<AIChannelType, Icon.FC> = {
  ai_accel: Icon.Units.Acceleration,
  ai_accel_4_wire_dc_voltage: Icon.Units.Acceleration,
  ai_accel_charge: Icon.Units.Acceleration,
  ai_bridge: Icon.Bridge,
  ai_charge: Icon.Units.Voltage,
  ai_current: Icon.Units.Current,
  ai_current_rms: Icon.Units.Current,
  ai_force_bridge_polynomial: Icon.Units.Force,
  ai_force_bridge_table: Icon.Units.Force,
  ai_force_bridge_two_point_lin: Icon.Units.Force,
  ai_force_iepe: Icon.Units.Force,
  ai_freq_voltage: Icon.Units.Voltage,
  ai_microphone: Icon.Sound,
  ai_pressure_bridge_polynomial: Icon.Units.Pressure,
  ai_pressure_bridge_table: Icon.Units.Pressure,
  ai_pressure_bridge_two_point_lin: Icon.Units.Pressure,
  ai_resistance: Icon.Units.Resistance,
  ai_rtd: Icon.Units.Temperature,
  ai_strain_gauge: Icon.Units.Strain,
  ai_temp_builtin: Icon.Units.Temperature,
  ai_thermistor_iex: Icon.Units.Temperature,
  ai_thermistor_vex: Icon.Units.Temperature,
  ai_thermocouple: Icon.Units.Temperature,
  ai_torque_bridge_polynomial: Icon.Units.Torque,
  ai_torque_bridge_table: Icon.Units.Torque,
  ai_torque_bridge_two_point_lin: Icon.Units.Torque,
  ai_velocity_iepe: Icon.Units.Velocity,
  ai_voltage: Icon.Units.Voltage,
  ai_voltage_rms: Icon.Units.Voltage,
  ai_voltage_with_excit: Icon.Units.Voltage,
};

export type CIChannel = ni.CIChannel;
export type CIChannelType = ni.device.CIChannelType;
export type CIFreqUnits = ni.CIFreqUnits;
export type CITimeUnits = ni.CITimeUnits;
export type CIPeriodUnits = ni.CITimeUnits;
export type CIPulseWidthUnits = ni.CITimeUnits;
export type CISemiPeriodUnits = ni.CITimeUnits;
export type CITwoEdgeSepUnits = ni.CITimeUnits;
export type CILinearVelocityUnits = ni.CILinearVelocityUnits;
export type CIAngularVelocityUnits = ni.CIAngularVelocityUnits;
export type CILinearPositionUnits = ni.CILinearPositionUnits;
export type CIAngularPositionUnits = ni.CIAngularPositionUnits;
export type CIEdge = ni.CIEdge;
export type CIMeasMethod = ni.CIMeasMethod;
export type CICountDirection = ni.CICountDirection;
export type CIDecodingType = ni.CIDecodingType;
export const CI_CHANNEL_SCHEMAS = ni.CI_CHANNEL_SCHEMAS;

export const createCIChannel = (type: CIChannelType = "ci_frequency"): CIChannel =>
  ni.CI_CHANNEL_SCHEMAS[type].parse({ type });

export const CI_CHANNEL_TYPE_NAMES: Record<CIChannelType, string> = {
  ci_frequency: "Frequency",
  ci_edge_count: "Edge count",
  ci_period: "Period",
  ci_pulse_width: "Pulse width",
  ci_semi_period: "Semi period",
  ci_two_edge_sep: "Two edge separation",
  ci_position_angular: "Position angular",
  ci_position_linear: "Position linear",
  ci_velocity_angular: "Velocity angular",
  ci_velocity_linear: "Velocity linear",
  ci_duty_cycle: "Duty cycle",
};

export const CI_CHANNEL_TYPE_ICONS: Record<CIChannelType, Icon.FC> = {
  ci_frequency: Icon.Wave.Square,
  ci_edge_count: Icon.Value,
  ci_period: Icon.Time,
  ci_pulse_width: Icon.AutoFitWidth,
  ci_semi_period: Icon.Range,
  ci_two_edge_sep: Icon.AutoFitWidth,
  ci_position_angular: Icon.Rotate,
  ci_position_linear: Icon.Linear,
  ci_velocity_angular: Icon.Rotate,
  ci_velocity_linear: Icon.Linear,
  ci_duty_cycle: Icon.Wave.Square,
};

export const AO_CURRENT_CHAN_TYPE = "ao_current";
export const AO_FUNC_GEN_CHAN_TYPE = "ao_func_gen";
export const AO_VOLTAGE_CHAN_TYPE = "ao_voltage";

export type AOChannel = ni.AOChannel;
export type AOChannelType = ni.device.AOChannelType;
export const AO_CHANNEL_SCHEMAS = ni.AO_CHANNEL_SCHEMAS;
export const AO_CHANNEL_TYPES = ni.device.AO_CHANNEL_TYPES;

/**
 * The range a channel switched to the type takes on the device: the widest current
 * range for a current channel. Undefined when the channel keeps its range.
 */
export const defaultAORange = (
  type: AOChannelType,
  hardware?: ni.device.Hardware,
): closedBounds.ClosedBounds | undefined =>
  type === "ao_current" ? widest(hardware?.aoCurrentRanges ?? []) : undefined;

export const createAOChannel = (type: AOChannelType = "ao_voltage"): AOChannel =>
  ni.AO_CHANNEL_SCHEMAS[type].parse(
    type === AO_FUNC_GEN_CHAN_TYPE ? { type, frequency: 1 } : { type },
  );

/**
 * Whether the hardware generates the channel's output from its config. The channel
 * runs with the task and has no command or state channel.
 */
export const isGenerated = (c: AOChannel): c is ni.AOFuncGenChannel =>
  c.type === AO_FUNC_GEN_CHAN_TYPE;

export const AO_CHANNEL_TYPE_NAMES: Record<AOChannelType, string> = {
  ao_current: "Current",
  ao_func_gen: "Function generator",
  ao_voltage: "Voltage",
};

export const AO_CHANNEL_TYPE_ICONS: Record<AOChannelType, Icon.FC> = {
  ao_current: Icon.Units.Current,
  ao_func_gen: Icon.Function,
  ao_voltage: Icon.Units.Voltage,
};

export type AnalogChannel = AIChannel | AOChannel;

/**
 * Returns the port an analog channel reads or drives, or null when its type has none.
 * The built-in temperature sensor is not wired to a port.
 */
export const channelPort = (channel: AnalogChannel): number | null =>
  "port" in channel ? channel.port : null;

export type DIChannel = ni.DIChannel;
export const createDIChannel = (): DIChannel =>
  ni.diChannelZ.parse({ type: "digital_input" });

export type DOChannel = ni.DOChannel;
export const createDOChannel = (): DOChannel =>
  ni.doChannelZ.parse({ type: "digital_output" });

export type DigitalChannel = DIChannel | DOChannel;

const deployReadRateShape = {
  sampleRate: z.number().positive().max(1000000),
  streamRate: z.number().positive().max(20000),
} as const;

const deployStateRateZ = z.number().positive().max(50000);

export const analogReadConfigZ = ni.analogReadConfigZ;

export const deployAnalogReadConfigZ = ni.analogReadConfigZ
  .safeExtend({
    ...deployReadRateShape,
    channels: z
      .array(ni.aiChannelZ)
      .check(validateScales)
      .check(Task.validateReadChannels)
      .check(Task.validateEnabledChannel)
      .check(Task.validateChannelDevices),
  })
  .check(Task.validateStreamRate);

export const ANALOG_READ_TYPE = `${PREFIX}_analog_read`;

export const ANALOG_READ_SCHEMAS = {
  type: z.literal(ANALOG_READ_TYPE),
  config: analogReadConfigZ,
  statusData: Task.fieldErrorsZ.nullish(),
} as const satisfies task.Schemas;

export type AnalogReadSchemas = typeof ANALOG_READ_SCHEMAS;

export const counterReadConfigZ = ni.counterReadConfigZ;

export const deployCounterReadConfigZ = ni.counterReadConfigZ
  .safeExtend({
    ...deployReadRateShape,
    channels: z
      .array(ni.ciChannelZ)
      .check(validateScales)
      .check(Task.validateReadChannels)
      .check(Task.validateEnabledChannel)
      .check(Task.validateChannelDevices),
  })
  .check(Task.validateStreamRate);

export const COUNTER_READ_TYPE = `${PREFIX}_counter_read`;

export const COUNTER_READ_SCHEMAS = {
  type: z.literal(COUNTER_READ_TYPE),
  config: counterReadConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type CounterReadSchemas = typeof COUNTER_READ_SCHEMAS;

const aoChannelZ = z.discriminatedUnion("type", [
  ni.aoCurrentChannelZ,
  ni.aoFuncGenChannelZ.extend({
    frequency: z.number().gt(0, "Frequency must be greater than 0 Hz"),
  }),
  ni.aoVoltageChannelZ,
]);

export const analogWriteConfigZ = ni.analogWriteConfigZ.extend({
  channels: aoChannelZ.array().default(() => []),
});

export const deployAnalogWriteConfigZ = analogWriteConfigZ.extend({
  stateRate: deployStateRateZ,
  channels: z
    .array(aoChannelZ)
    .check(validateScales)
    .check(Task.validateWriteChannels)
    .check(Task.validateEnabledChannel)
    .check(Task.validateChannelDevices),
});

export const ANALOG_WRITE_TYPE = `${PREFIX}_analog_write`;

export const ANALOG_WRITE_SCHEMAS = {
  type: z.literal(ANALOG_WRITE_TYPE),
  config: analogWriteConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type AnalogWriteSchemas = typeof ANALOG_WRITE_SCHEMAS;

export const digitalReadConfigZ = ni.digitalReadConfigZ;

export const deployDigitalReadConfigZ = ni.digitalReadConfigZ
  .safeExtend({
    ...deployReadRateShape,
    channels: z
      .array(ni.diChannelZ)
      .check(Task.validateReadChannels)
      .check(Task.validateEnabledChannel)
      .check(Task.validateChannelDevices),
  })
  .check(Task.validateStreamRate);

export const DIGITAL_READ_TYPE = `${PREFIX}_digital_read`;

export const DIGITAL_READ_SCHEMAS = {
  type: z.literal(DIGITAL_READ_TYPE),
  config: digitalReadConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type DigitalReadSchemas = typeof DIGITAL_READ_SCHEMAS;

export const digitalWriteConfigZ = ni.digitalWriteConfigZ;

export const deployDigitalWriteConfigZ = ni.digitalWriteConfigZ.extend({
  stateRate: deployStateRateZ,
  channels: z
    .array(ni.doChannelZ)
    .check(Task.validateWriteChannels)
    .check(Task.validateEnabledChannel)
    .check(Task.validateChannelDevices),
});

export const DIGITAL_WRITE_TYPE = `${PREFIX}_digital_write`;

export const DIGITAL_WRITE_SCHEMAS = {
  type: z.literal(DIGITAL_WRITE_TYPE),
  config: digitalWriteConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;

export type DigitalWriteSchemas = typeof DIGITAL_WRITE_SCHEMAS;

export const SCAN_TYPE = `${PREFIX}_scanner`;

export const SCAN_SCHEMAS = {
  type: z.literal(SCAN_TYPE),
  config: ni.scanConfigZ,
  statusData: z.unknown().optional(),
} as const satisfies task.Schemas;
