// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni } from "@synnaxlabs/client";
import { closedBounds, unique } from "@synnaxlabs/x";
import type { z } from "zod";

import type { Device } from "@/feature/ni/device";
import {
  accepts,
  ANALOG_INPUT,
  ANALOG_OUTPUT,
  type Claim,
  claimsOf,
  COUNTER_INPUT,
  digitalPorts,
  lineClaims,
  type PortKind,
} from "@/feature/ni/task/ports";
import {
  AI_CHANNEL_TYPE_NAMES,
  type AIChannel,
  AO_CHANNEL_TYPE_NAMES,
  CI_CHANNEL_TYPE_NAMES,
  type DigitalChannel,
  TERMINAL_CONFIG_NAMES,
} from "@/feature/ni/task/types";
import { Task } from "@/platform/task";

const hardwareOf = (
  devices: Device.View[],
  key: string | undefined,
): ni.device.Hardware | undefined => devices.find((d) => d.key === key)?.hardware;

const conflictMessage = (port: string, claim: Claim, enabled: Claim[]): string => {
  if (claim.negative) return `Another channel uses ${port}, its negative input`;
  if (enabled.some((c) => c.negative))
    return `${port} is the negative input of another channel`;
  return `Another channel uses ${port}`;
};

// Each device has its own ports, so only the channels on one device can conflict.
const reportConflicts = <C extends Task.Channel & { device?: string }>(
  kind: PortKind<C>,
  channels: C[],
  devices: Device.View[],
  report: Task.ReportIssue,
): void => {
  for (const key of unique.unique(channels.map(({ device }) => device)))
    Task.Port.reportConflicts(
      claimsOf(
        kind,
        channels.filter(({ device }) => device === key),
        hardwareOf(devices, key),
      ),
      channels,
      report,
      { message: conflictMessage },
    );
};

const lower = (name: string): string => name.charAt(0).toLowerCase() + name.slice(1);

const formatRate = (hz: number): string => `${Math.floor(hz).toLocaleString()} Hz`;

const formatMinRate = (hz: number): string => {
  const rate = hz.toLocaleString(undefined, {
    maximumSignificantDigits: 6,
    roundingMode: "ceil",
  });
  return `${rate} Hz`;
};

const THERMOCOUPLE: AIChannel["type"] = "ai_thermocouple";

// A device that reads thermocouples adds a CJC and an autozero channel to its scan.
const SCAN_CHANNELS_PER_THERMOCOUPLE_DEVICE = 2;

const checkAnalogRate = (
  config: ni.AnalogReadConfig,
  devices: Device.View[],
  report: Task.ReportIssue,
): void => {
  for (const { key, model, hardware } of devices) {
    if (hardware == null) continue;
    const enabled = config.channels.filter((c) => c.device === key && !c.disabled);
    if (enabled.length === 0) continue;
    const min = hardware.aiMinRate;
    if (min != null && config.sampleRate < min) {
      report(["sampleRate"], `${model} samples at least ${formatMinRate(min)}`);
      continue;
    }
    const single = hardware.aiMaxSingleChannelRate;
    if (single != null && config.sampleRate > single) {
      report(["sampleRate"], `${model} samples at most ${formatRate(single)}`);
      continue;
    }
    const multi = hardware.aiMaxMultiChannelRate;
    if (multi == null) continue;
    let count = enabled.length;
    if (enabled.some((c) => c.type === THERMOCOUPLE))
      count += SCAN_CHANNELS_PER_THERMOCOUPLE_DEVICE;
    if (count < 2 || config.sampleRate <= multi / count) continue;
    const max = formatRate(multi / count);
    report(
      ["sampleRate"],
      `${model} may not sample ${count} channels faster than ${max}`,
      "warning",
    );
  }
};

const format = (value: number): number => Number(value.toPrecision(6));

/**
 * Reports a channel whose expected values fit in no range of the device. An empty list
 * means DAQmx did not report the ranges.
 */
const checkRange = (
  { range }: { range: closedBounds.ClosedBounds },
  ranges: closedBounds.ClosedBounds[],
  symbol: string,
  path: (string | number)[],
  report: Task.ReportIssue,
): void => {
  if (ranges.length === 0) return;
  if (ranges.some((r) => closedBounds.contains(r, range))) return;
  const upperFits = ranges.some((r) => closedBounds.contains(r, range.upper));
  report(
    [...path, "range", upperFits ? "lower" : "upper"],
    `The device has no range from ${format(range.lower)} to ${format(range.upper)} ${symbol}`,
  );
};

/**
 * Checks an analog read config against the ports of its devices: the ports two
 * channels on a device share, each channel's port, type, terminal configuration, and
 * range, and the sample rate. Only the port checks run on a device with no port data.
 */
export const analogReadHardwareZ = (devices: Device.View[]): z.ZodType =>
  Task.check<ni.AnalogReadConfig>((config, report) => {
    const { channels } = config;
    reportConflicts(ANALOG_INPUT, channels, devices, report);
    for (const [i, c] of channels.entries()) {
      const hardware = hardwareOf(devices, c.device);
      if (c.disabled || hardware == null || !("port" in c)) continue;
      const name = `ai${c.port}`;
      const port = hardware.analogInputs.find((p) => p.port === c.port);
      if (port == null) {
        report(["channels", i, "port"], `The device has no port ${name}`);
        continue;
      }
      if (!accepts(port.types, c.type))
        report(
          ["channels", i, "type"],
          `${name} does not take ${lower(AI_CHANNEL_TYPE_NAMES[c.type])} channels`,
        );
      if (
        "terminalConfig" in c &&
        c.terminalConfig !== "Cfg_Default" &&
        !accepts(port.terminalConfigs, c.terminalConfig)
      )
        report(
          ["channels", i, "terminalConfig"],
          `${name} does not take ${lower(TERMINAL_CONFIG_NAMES[c.terminalConfig])}`,
        );
      if (c.type === "ai_voltage")
        checkRange(c, hardware.aiVoltageRanges, "V", ["channels", i], report);
      if (c.type === "ai_current" && c.shuntResistorLoc !== "External")
        checkRange(c, hardware.aiCurrentRanges, "A", ["channels", i], report);
    }
    checkAnalogRate(config, devices, report);
  });

/** Checks an analog write config against the ports of its devices. */
export const analogWriteHardwareZ = (devices: Device.View[]): z.ZodType =>
  Task.check<ni.AnalogWriteConfig>(({ channels }, report) => {
    reportConflicts(ANALOG_OUTPUT, channels, devices, report);
    for (const [i, c] of channels.entries()) {
      const hardware = hardwareOf(devices, c.device);
      if (c.disabled || hardware == null) continue;
      const name = `ao${c.port}`;
      const port = hardware.analogOutputs.find((p) => p.port === c.port);
      if (port == null) {
        report(["channels", i, "port"], `The device has no port ${name}`);
        continue;
      }
      if (!accepts(port.types, c.type))
        report(
          ["channels", i, "type"],
          `${name} does not take ${lower(AO_CHANNEL_TYPE_NAMES[c.type])} channels`,
        );
      if (c.type === "ao_voltage")
        checkRange(c, hardware.aoVoltageRanges, "V", ["channels", i], report);
      if (c.type === "ao_current")
        checkRange(c, hardware.aoCurrentRanges, "A", ["channels", i], report);
    }
  });

/** Checks a counter read config against the counters of its devices. */
export const counterReadHardwareZ = (devices: Device.View[]): z.ZodType =>
  Task.check<ni.CounterReadConfig>(({ channels }, report) => {
    reportConflicts(COUNTER_INPUT, channels, devices, report);
    for (const [i, c] of channels.entries()) {
      const hardware = hardwareOf(devices, c.device);
      if (c.disabled || hardware == null) continue;
      const name = `ctr${c.port}`;
      const port = hardware.counterInputs.find((p) => p.port === c.port);
      if (port == null) {
        report(["channels", i, "port"], `The device has no counter ${name}`);
        continue;
      }
      if (!accepts(port.types, c.type))
        report(
          ["channels", i, "type"],
          `${name} does not take ${lower(CI_CHANNEL_TYPE_NAMES[c.type])} channels`,
        );
    }
  });

/**
 * Checks a digital config against the ports of its devices: the lines two channels on a
 * device share, each line's port, and its place in the port's width.
 */
export const digitalHardwareZ = (
  devices: Device.View[],
  direction: "input" | "output",
): z.ZodType =>
  Task.check<{ channels: DigitalChannel[] }>(({ channels }, report) => {
    for (const key of unique.unique(channels.map(({ device }) => device)))
      Task.Port.reportConflicts(
        lineClaims(channels.filter(({ device }) => device === key)),
        channels,
        report,
        { field: "line" },
      );
    for (const [i, c] of channels.entries()) {
      const hardware = hardwareOf(devices, c.device);
      if (c.disabled || hardware == null) continue;
      const port = digitalPorts(hardware, direction).find((p) => p.port === c.port);
      if (port == null) {
        report(
          ["channels", i, "port"],
          `The device has no digital ${direction} port${c.port}`,
        );
        continue;
      }
      if (c.line >= port.lines)
        report(
          ["channels", i, "line"],
          `port${c.port} has ${port.lines} lines, numbered 0 to ${port.lines - 1}`,
        );
    }
  });
