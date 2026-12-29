// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni, task } from "@synnaxlabs/client";
import { unique } from "@synnaxlabs/x";

import {
  ANALOG_INPUT,
  ANALOG_OUTPUT,
  COUNTER_INPUT,
  lineName,
  linePrefix,
  type PortKind,
} from "@/feature/ni/task/ports";
import {
  type AIChannel,
  ANALOG_READ_SCHEMAS,
  ANALOG_READ_TYPE,
  ANALOG_WRITE_SCHEMAS,
  ANALOG_WRITE_TYPE,
  COUNTER_READ_SCHEMAS,
  COUNTER_READ_TYPE,
  DIGITAL_READ_SCHEMAS,
  DIGITAL_READ_TYPE,
  DIGITAL_WRITE_SCHEMAS,
  DIGITAL_WRITE_TYPE,
  type DigitalChannel,
} from "@/feature/ni/task/types";
import { Device } from "@/platform/device";
import type { Task } from "@/platform/task";

// A thermocouple can take its reference temperature from another analog input.
const portsRead = (channel: AIChannel, hardware: ni.device.Hardware): string[] => {
  const ports = ANALOG_INPUT.holds(channel, hardware);
  return "cjc" in channel && channel.cjc.source === "chan"
    ? [...ports, `${ANALOG_INPUT.prefix}${channel.cjc.port}`]
    : ports;
};

/**
 * Returns the ports of the device and the ones that the tasks use, or null for a device
 * whose ports no scan has reported.
 */
export const devicePorts = (
  { key, hardware }: Pick<ni.device.Device, "key" | "hardware">,
  tasks: Pick<task.Task, "type" | "config">[],
): Device.Ports | null => {
  if (hardware == null) return null;
  // The channels of one task can be on several devices.
  const here =
    <C extends { device?: ni.device.Key }>(portsOf: (channel: C) => string[]) =>
    (channel: C) =>
      channel.device === key ? portsOf(channel) : [];
  const holdsOf = <C extends Task.Channel & { device?: ni.device.Key }>({
    holds,
  }: PortKind<C>) => here((channel: C) => holds(channel, hardware));
  const lineOf = here(({ port, line }: DigitalChannel) => [lineName(port, line)]);
  const used = Device.readUsedPorts(tasks, {
    [ANALOG_READ_TYPE]: Device.createReadPorts(
      ANALOG_READ_SCHEMAS.config,
      here((channel) => portsRead(channel, hardware)),
    ),
    [ANALOG_WRITE_TYPE]: Device.createReadPorts(
      ANALOG_WRITE_SCHEMAS.config,
      holdsOf(ANALOG_OUTPUT),
    ),
    [COUNTER_READ_TYPE]: Device.createReadPorts(
      COUNTER_READ_SCHEMAS.config,
      holdsOf(COUNTER_INPUT),
    ),
    [DIGITAL_READ_TYPE]: Device.createReadPorts(DIGITAL_READ_SCHEMAS.config, lineOf),
    [DIGITAL_WRITE_TYPE]: Device.createReadPorts(DIGITAL_WRITE_SCHEMAS.config, lineOf),
  });
  if (used == null) return null;
  const numbered = [ANALOG_INPUT, ANALOG_OUTPUT, COUNTER_INPUT].map(
    ({ prefix, ports }) => ({
      prefix,
      numbers: unique.unique(ports(hardware).map(({ port }) => port)),
    }),
  );
  const lines = hardware.digitalPorts.map(({ port, lines }) => ({
    prefix: linePrefix(port),
    numbers: Array.from({ length: lines }, (_, line) => line),
  }));
  return { banks: [...numbered, ...lines], used };
};
