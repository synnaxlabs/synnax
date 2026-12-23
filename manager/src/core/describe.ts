// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";

import type { Condition, Snapshot } from "@/core/snapshot";

const TITLES: Record<Condition, string> = {
  running: "Running",
  starting: "Starting",
  stopping: "Stopping",
  held: "Stopped",
  stopped: "Stopped",
  crashed: "Stopped by itself",
  failed: "Can't start",
  unknown: "Can't tell",
};

const VARIANTS: Record<Condition, Status.Variant> = {
  running: "success",
  starting: "loading",
  stopping: "loading",
  held: "warning",
  stopped: "warning",
  crashed: "error",
  failed: "error",
  unknown: "warning",
};

const STEPS: Record<installation.Step, string> = {
  config: "Reading the settings",
  data: "Opening the data",
  services: "Loading channels and users",
  port: "Opening its port",
  driver: "Starting the Driver",
};

/** @returns the cause in one short line. */
const describeCause = (cause: installation.Cause): string => {
  switch (cause.type) {
    case "port_in_use":
      return `${cause.program ?? "Another program"} is using port ${cause.port}`;
    case "disk_full":
      return "The disk is full";
    case "data_locked":
      return "Another program is using its data";
    case "data_refused":
      return "This version can't open its data";
    case "config_invalid":
      return "A setting is wrong";
    case "certificate_invalid":
      return "Its certificate can't be used";
    case "driver_unavailable":
      return "The Driver can't load";
    case "other":
      return cause.message;
  }
};

/** @returns the reason for the condition in one short line, or an empty string. */
const describeReason = ({ condition, state, hold }: Snapshot): string => {
  switch (condition) {
    case "running":
    case "stopped":
      return "";
    case "starting":
      return state == null ? "This can take a moment" : STEPS[state.step];
    case "stopping":
      return "Saving what is left";
    case "held":
      if (hold == null) return "By an administrator";
      return `By ${hold.user} at ${hold.created.toString("time", "local")}`;
    case "crashed":
    case "failed":
      return state?.cause == null ? "No cause was found" : describeCause(state.cause);
    case "unknown":
      return "The system did not answer";
  }
};

export interface Description {
  variant: Status.Variant;
  /** What the Core does, in one or two words. */
  title: string;
  /** Why, in one short line. Empty when the title says it all. */
  reason: string;
}

/** @returns the words that every surface of the tool shows for the snapshot. */
export const describe = (snapshot: Snapshot): Description => ({
  variant: VARIANTS[snapshot.condition],
  title: TITLES[snapshot.condition],
  reason: describeReason(snapshot),
});
