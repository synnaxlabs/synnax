// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni } from "@synnaxlabs/client";
import { deep, id } from "@synnaxlabs/x";

import type { Device } from "@/feature/ni/device";
import {
  ANALOG_INPUT,
  ANALOG_OUTPUT,
  claimsOf,
  COUNTER_INPUT,
  digitalPorts,
  lineClaims,
  lineName,
  lowestFreePort,
} from "@/feature/ni/task/ports";
import {
  type AIChannel,
  type AOChannel,
  type CIChannel,
  createAIChannel,
  createAOChannel,
  createCIChannel,
  createDIChannel,
  createDOChannel,
  defaultAIVoltageRange,
  type DIChannel,
  type DigitalChannel,
  type DOChannel,
  isGenerated,
} from "@/feature/ni/task/types";
import { Task } from "@/platform/task";

/** Where a new channel goes. Each field it leaves out takes a default. */
export interface Placement {
  /** The channel to copy. Defaults to the last channel. */
  copy?: string;
  /** Defaults to the copied channel's device. */
  device?: string;
  /** Defaults to the lowest free port on the device. */
  port?: number;
}

const template = <C extends Task.Channel>(channels: C[], zero: C, copy?: string): C =>
  deep.copy(Task.channelToCopy(channels, copy) ?? zero);

const hardwareOf = (
  devices: Device.View[],
  key: string | undefined,
): ni.device.Hardware | undefined => devices.find((d) => d.key === key)?.hardware;

/**
 * Creates an analog input channel. Without a port, it takes the lowest port on its
 * device that is free, along with its negative input when the channel is
 * differential. An unscaled voltage channel that copies no channel on its own device
 * takes the widest voltage range of that device.
 */
export const createNextAI = (
  channels: AIChannel[],
  { copy, device, port }: Placement = {},
  devices: Device.View[] = [],
): AIChannel => {
  const source = Task.channelToCopy(channels, copy);
  const next: AIChannel = {
    ...deep.copy(source ?? createAIChannel()),
    key: id.create(),
    ...Task.READ_CHANNEL_OVERRIDE,
  };
  if (device != null) next.device = device;
  const hardware = hardwareOf(devices, next.device);
  const sameDevice = source != null && source.device === next.device;
  if (next.type === "ai_voltage" && next.customScale.type === "none" && !sameDevice)
    next.range = defaultAIVoltageRange(hardware);

  if (!("port" in next)) return next;
  if (port != null) return { ...next, port };
  const own = channels.filter((c) => c.device === next.device);
  const free = lowestFreePort(
    hardware == null ? null : ANALOG_INPUT.ports(hardware),
    claimsOf(ANALOG_INPUT, own, hardware),
    (p) => ANALOG_INPUT.holds({ ...next, port: p.port }, hardware),
  );
  return { ...next, port: free };
};

/**
 * Creates an analog output channel on the lowest free port of its device, or on the
 * given one.
 */
export const createNextAO = (
  channels: AOChannel[],
  { copy, device, port }: Placement = {},
  devices: Device.View[] = [],
): AOChannel => {
  const base = template(channels, createAOChannel(), copy);
  const next: AOChannel = isGenerated(base)
    ? { ...base, key: id.create() }
    : { ...base, key: id.create(), ...Task.WRITE_CHANNEL_OVERRIDE };
  if (device != null) next.device = device;
  const hardware = hardwareOf(devices, next.device);
  const own = channels.filter((c) => c.device === next.device);
  next.port =
    port ??
    lowestFreePort(
      hardware == null ? null : ANALOG_OUTPUT.ports(hardware),
      claimsOf(ANALOG_OUTPUT, own, hardware),
      (p) => ANALOG_OUTPUT.holds({ ...next, port: p.port }),
    );
  return next;
};

/** Creates a counter channel on the lowest free counter of its device. */
export const createNextCI = (
  channels: CIChannel[],
  { copy, device, port }: Placement = {},
  devices: Device.View[] = [],
): CIChannel => {
  const next: CIChannel = {
    ...template(channels, createCIChannel(), copy),
    key: id.create(),
    ...Task.READ_CHANNEL_OVERRIDE,
  };
  if (device != null) next.device = device;
  const hardware = hardwareOf(devices, next.device);
  const own = channels.filter((c) => c.device === next.device);
  next.port =
    port ??
    lowestFreePort(
      hardware == null ? null : COUNTER_INPUT.ports(hardware),
      claimsOf(COUNTER_INPUT, own, hardware),
      (p) => COUNTER_INPUT.holds({ ...next, port: p.port }),
    );
  return next;
};

/** Where a new digital channel goes. Each field it leaves out takes a default. */
export interface LinePlacement {
  port?: number;
  line?: number;
  /** The channel to copy. Defaults to the last channel. */
  copy?: string;
  /** Defaults to the copied channel's device. */
  device?: string;
}

const createDigitalChannel = <C extends DigitalChannel>(
  channels: C[],
  zero: C,
  direction: "input" | "output",
  placement: LinePlacement,
  devices: Device.View[],
): C => {
  const source = Task.channelToCopy(channels, placement.copy);
  const next = {
    ...zero,
    key: id.create(),
    device: placement.device ?? source?.device,
  };
  if (placement.port != null && placement.line != null)
    return { ...next, port: placement.port, line: placement.line };
  const taken = lineClaims(channels.filter((c) => c.device === next.device));
  const hardware = hardwareOf(devices, next.device);
  const ports = hardware == null ? [] : digitalPorts(hardware, direction);
  for (const { port, lines } of ports) {
    if (placement.port != null && port !== placement.port) continue;
    for (let line = 0; line < lines; line++)
      if (!taken.has(lineName(port, line))) return { ...next, port, line };
  }
  const port = placement.port ?? source?.port ?? next.port;
  let line = 0;
  while (taken.has(lineName(port, line))) line++;
  return { ...next, port, line };
};

/**
 * Creates a digital input channel on the lowest free line of its device. Without port
 * data, it takes the lowest free line of the copied channel's port.
 */
export const createNextDI = (
  channels: DIChannel[],
  placement: LinePlacement = {},
  devices: Device.View[] = [],
): DIChannel =>
  createDigitalChannel(channels, createDIChannel(), "input", placement, devices);

/** Creates a digital output channel, as createNextDI does. */
export const createNextDO = (
  channels: DOChannel[],
  placement: LinePlacement = {},
  devices: Device.View[] = [],
): DOChannel =>
  createDigitalChannel(channels, createDOChannel(), "output", placement, devices);
