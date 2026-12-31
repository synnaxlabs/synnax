// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import type { link } from "@synnaxlabs/client/link/internal";
import type { Status } from "@synnaxlabs/lyra/status";
import { semver, strings } from "@synnaxlabs/x";

import { Version } from "@/platform/version";

const OBSTACLES: Record<link.UpdateObstacle, string> = {
  no_service:
    "It does not run as a service on Windows or macOS. Update it on its computer.",
  setting_off:
    "Its updates from the Console are off. Turn them on in Synnax Core Manager on its computer.",
  not_encrypted:
    "The connection to it is not encrypted. Use TLS, or update it on its computer.",
  unreachable: "It is not connected.",
  denied: "Only an administrator of it can update it.",
  newer: "It has a newer release.",
  refused:
    "It went back from this release before. Allow it again in Synnax Core Manager on its computer.",
};

/** What the dialog says of one Core. */
export interface Words {
  message: string;
  description: string;
}

/** Whether the Core has the release already, so only its Drivers can still update. */
const isCurrent = ({ version }: link.PlannedCore, to: string): boolean =>
  version != null && semver.equal(version, to);

/** Whether the update can do something for the Core. */
export const canUpdate = (core: link.PlannedCore, to: string): boolean =>
  core.obstacles.length === 0 &&
  (!isCurrent(core, to) || (core.drivers != null && core.drivers.length > 0));

const join = (names: string[]): string => strings.naturalLanguageJoin(names);

const describeCost = (core: link.PlannedCore, to: string): string[] => {
  const { activities, drivers } = core;
  const costs: string[] = [];
  if (isCurrent(core, to)) costs.push("It has this release. Its Drivers update.");
  else if (activities.length === 0) costs.push("Recording stops until it is back.");
  else
    costs.push(
      `It interrupts ${installation.countRecordings(activities)}: ${join(
        installation.sortActivities(activities).map(({ name }) => name),
      )}.${installation.describeLeftStopped(activities)}`,
    );
  for (const { name, tasks } of drivers ?? [])
    if (tasks.length > 0)
      costs.push(`The Driver ${name} stops ${join(tasks.map(({ name }) => name))}.`);
  return costs;
};

/** Says what the update does to a Core, or why it cannot update from here. */
export const describePlanned = (core: link.PlannedCore, to: string): Words => {
  const { name, version, obstacles, hasUnreadLinks } = core;
  let message = name;
  if (version != null) {
    message += ` ${Version.format(version)}`;
    if (canUpdate(core, to) && !isCurrent(core, to))
      message += ` to ${Version.format(to)}`;
  }
  const sentences = obstacles.map((obstacle) => OBSTACLES[obstacle]);
  if (sentences.length === 0)
    sentences.push(
      ...(canUpdate(core, to) ? describeCost(core, to) : ["It has this release."]),
    );
  // A Core that is away has no links to read either.
  if (hasUnreadLinks && !obstacles.includes("unreachable"))
    sentences.push("Its links cannot be read, so a Core behind it can be missing.");
  return { message, description: sentences.join(" ") };
};

const STEPS: Partial<Record<string, string>> = {
  download: "Getting the new release",
  stop: "Stopping",
  install: "Installing",
  start: "Starting",
  restore: "Putting its earlier release back",
} satisfies Record<installation.UpdateStage["key"], string>;

const STOPS: Record<link.UpdateStop, Words> = {
  unreachable: {
    message: "Not connected",
    description: "Nothing was asked of it, and it has its earlier release.",
  },
  blocked: {
    message: "Cannot update from here",
    description: "It does not let this Console update it.",
  },
  busy: {
    message: "Another update goes on",
    description: "Wait until that one ends, then check again.",
  },
  refused: {
    message: "Refused the update",
    description: "It has its earlier release.",
  },
  not_started: {
    message: "Did not start the update",
    description: "It answers with its earlier release.",
  },
  failed: {
    message: "Update failed",
    description: "It went back to its earlier release.",
  },
  not_back: {
    message: "Did not come back",
    description: "Look at Synnax Core Manager on its computer.",
  },
  disk_full: {
    message: "Data is not being saved",
    description: "It has the new release, but its disk is full. Free space on it.",
  },
  driver: {
    message: "A Driver did not update",
    description: "The Core has the new release.",
  },
};

export interface ProgressWords extends Words {
  variant: Status.Variant;
}

const describeDrivers = (drivers: link.DriverProgress[]): string[] =>
  drivers
    .filter(({ stage }) => stage === "left" || stage === "stopped")
    .map(
      ({ driver: { name }, detail = "" }) =>
        `The Driver ${name} keeps its release. ${detail}`,
    );

/** Says where a Core is in the update. */
export const describeProgress = (
  { stage, step, drivers, stop, detail }: link.CoreProgress,
  to: string,
): ProgressWords => {
  if (stage === "waiting")
    return { variant: "disabled", message: "Waiting", description: "" };
  if (stage === "updating")
    return {
      variant: "loading",
      message: (step != null ? STEPS[step] : undefined) ?? "Updating",
      description: "",
    };
  if (stage === "drivers") {
    const names = drivers
      .filter(({ stage }) => stage === "updating")
      .map(({ driver }) => driver.name);
    return {
      variant: "loading",
      message: `Updating ${names.length === 0 ? "its Drivers" : `the Driver ${join(names)}`}`,
      description: "",
    };
  }
  if (stage === "done")
    return {
      variant: "success",
      message: `Has ${Version.format(to)}`,
      description: describeDrivers(drivers).join(" "),
    };
  const { message, description } = STOPS[stop ?? "failed"];
  const sentences =
    stop === "driver" ? [description, ...describeDrivers(drivers)] : [description];
  // The codes of a block are for the plan, which has words for them.
  if (stop !== "driver" && stop !== "blocked" && detail != null) sentences.push(detail);
  return { variant: "error", message, description: sentences.join(" ") };
};
