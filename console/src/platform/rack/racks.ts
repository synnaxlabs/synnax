// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { rack } from "@synnaxlabs/client";
import { Rack, Synnax } from "@synnaxlabs/pluto";

const isRunning = (r: rack.Payload): boolean => r.status?.details.running === true;

/** Whether the rack's Driver is running and reports no error, so it can run tasks. */
export const isReady = (r: rack.Payload): boolean =>
  isRunning(r) && r.status?.variant !== "error";

/** Whether the rack's Driver is starting, so it takes no commands yet. */
export const isStarting = (r: rack.Payload): boolean => r.status?.variant === "loading";

export interface BlockedReasonArgs {
  /** The integration the rack must run, such as "opc". */
  integration: rack.Integration;
  /** The integration's display name, such as "OPC UA". */
  name: string;
  /** Checks only this rack. */
  rack?: rack.Key;
  /** Whether the Core is out of reach, so that no Driver status is known. */
  unreachable?: boolean;
}

const canConnect = (r: rack.Payload, integration: rack.Integration): boolean =>
  isReady(r) && r.integrations.includes(integration);

/**
 * Returns the rack a new connection starts with: the only ready rack that runs the
 * integration, or undefined when there are none or several.
 */
export const getDefault = (
  racks: rack.Payload[],
  integration: rack.Integration,
): rack.Key | undefined => {
  const usable = racks.filter((r) => canConnect(r, integration));
  return usable.length === 1 ? usable[0].key : undefined;
};

/** Status text for why no rack can run an integration. */
export interface BlockedReason {
  /** What blocks it, such as "Driver not running". */
  message: string;
  /** What to do now. */
  description?: string;
}

/** Replaces a reason that comes from the status of a Driver during an outage. */
const UNKNOWN_REASON = {
  message: "Driver status unknown",
  description: "The Console cannot reach the Core.",
} as const satisfies BlockedReason;

interface PlatformLimit {
  /** The sentence that names the platforms whose Driver cannot run the integration. */
  sentence: string;
  /** Completes "If <rack>" for a rack whose Driver can run it. */
  fits: string;
}

/** The integrations that a Driver on some platforms is built without. */
const PLATFORM_LIMITS: Partial<Record<rack.Integration, PlatformLimit>> = {
  can: {
    sentence: "Only a Driver on Linux or Windows can run CAN.",
    fits: "runs on Linux or Windows",
  },
  ni: { sentence: "A Driver on macOS cannot run NI.", fits: "does not run on macOS" },
  labjack: {
    sentence: "A Driver on NI Linux Real-Time cannot run LabJack.",
    fits: "does not run on NI Linux Real-Time",
  },
  modbus: {
    sentence: "A Driver on NI Linux Real-Time cannot run Modbus.",
    fits: "does not run on NI Linux Real-Time",
  },
};

/** The integrations whose tasks the Core runs itself, also without a Driver. */
const RUN_BY_CORE: ReadonlySet<rack.Integration> = new Set(["link"]);

/** Returns why no rack can run the integration, or null if one can. */
export const getBlockedReason = (
  racks: rack.Payload[],
  { integration, name, rack: key, unreachable = false }: BlockedReasonArgs,
): BlockedReason | null => {
  if (RUN_BY_CORE.has(integration)) return null;
  const limit = PLATFORM_LIMITS[integration];
  if (key == null) {
    if (racks.some((r) => canConnect(r, integration))) return null;
    if (unreachable && racks.some((r) => r.integrations.includes(integration)))
      return UNKNOWN_REASON;
    const starting = racks.find(
      (r) => isStarting(r) && r.integrations.includes(integration),
    );
    if (starting?.status != null)
      return {
        message: starting.status.message,
        description: starting.status.description,
      };
    const start = `Start a Driver with ${name} enabled.`;
    return {
      message: `No running Driver has ${name} enabled`,
      description: limit == null ? start : `${limit.sentence} ${start}`,
    };
  }
  const r = racks.find((r) => r.key === key);
  if (r == null)
    return {
      message: "This Driver no longer exists",
      description: "Pick another Driver.",
    };
  if (!isReady(r)) {
    if (unreachable) return UNKNOWN_REASON;
    // An error of the Driver, "Driver is starting", or "Driver disabled" on a Core
    // without its Driver says more than that the Driver is not running.
    if (
      r.status?.variant === "error" ||
      r.status?.variant === "disabled" ||
      r.status?.variant === "loading"
    )
      return { message: r.status.message, description: r.status.description };
    return {
      message: "Driver not running",
      description: `Start the Driver on ${r.name}.`,
    };
  }
  if (!r.integrations.includes(integration))
    return {
      message: `${r.name} does not have ${name} enabled`,
      description:
        limit == null
          ? `Enable ${name} in the Driver config on ${r.name}, then restart the Driver.`
          : `${limit.sentence} If ${r.name} ${limit.fits}, enable ${name} in its ` +
            "Driver config, then restart the Driver.",
    };
  return null;
};

export interface OffReasonArgs extends Omit<BlockedReasonArgs, "integration"> {}

/** Returns why an integration is off, when no rack in the view lists it. */
export const getOffReason = (
  racks: rack.Payload[],
  { name, rack: key, unreachable = false }: OffReasonArgs,
): Required<BlockedReason> => {
  const description = `${name} is off when the Driver configuration disables it, or when the Driver's computer cannot run it. See the checks below.`;
  const scope = racks.find((r) => r.key === key);
  if (scope != null)
    return { message: `${scope.name} does not have ${name} enabled`, description };
  // Whether a Driver runs is unknown, but the integrations of each rack still hold.
  if (unreachable) return { message: `No Driver has ${name} enabled`, description };
  if (racks.some(isReady))
    return { message: `Your Driver is running, but ${name} is off`, description };
  const starting = racks.find(isStarting)?.status;
  return {
    message: starting?.message ?? "No Driver is running",
    description:
      starting?.description ??
      "Start the Synnax Driver on the computer the hardware connects to.",
  };
};

export interface UseBlockedReasonArgs extends Omit<
  BlockedReasonArgs,
  "rack" | "unreachable"
> {
  /** The rack to check. Null or 0 checks every rack. */
  rack: rack.Key | null;
}

/**
 * Returns {@link getBlockedReason} for the Core's racks, or null until they resolve.
 * Null args check nothing.
 */
export const useBlockedReason = (
  args: UseBlockedReasonArgs | null,
): BlockedReason | null => {
  const { data } = Rack.useResultMultiple({});
  const unreachable = Synnax.useUnreachable();
  if (args == null || data == null) return null;
  const { rack: key, ...rest } = args;
  return getBlockedReason(data, {
    ...rest,
    rack: key == null || key === 0 ? undefined : key,
    unreachable,
  });
};
