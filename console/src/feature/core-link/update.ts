// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import { link } from "@synnaxlabs/client/link/internal";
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

/** What a plan updates. */
export interface Plan {
  cores: link.PlannedCore[];
  /** The keys of the Cores that are to update. */
  updated: string[];
  /** The release to update to. */
  to: string;
}

/** Whether the plan has something to say of the Core. */
export const needsLine = (core: link.PlannedCore, to: string): boolean =>
  !isCurrent(core, to) ||
  core.obstacles.length > 0 ||
  core.hasUnreadLinks ||
  core.drivers?.length !== 0;

const namesOf = (cores: link.PlannedCore[]): string =>
  join(cores.map(({ name }) => name));

const has = (cores: link.PlannedCore[]): string =>
  cores.length === 1 ? "has" : "have";

const describeDriverCost = (
  { name, tasks }: link.PlannedDriver,
  { behind, left }: link.UpdateRoute,
  cores: link.PlannedCore[],
): string => {
  const names = join(tasks.map(({ name }) => name));
  if (left.length > 0)
    return `The Driver ${name} keeps its release until ${namesOf(left)} ${has(left)} this one too.`;
  if (behind.length === 0) return `The Driver ${name} stops ${names}.`;
  const last = cores.filter(({ path }) => path.length === 0);
  return `After ${namesOf(last)} is back, the Driver ${name} updates and stops ${names}.`;
};

const describeCost = (
  core: link.PlannedCore,
  route: link.UpdateRoute,
  { cores, to }: Plan,
): string[] => {
  const { activities, drivers } = core;
  const costs: string[] = [];
  if (isCurrent(core, to)) costs.push("It has this release. Its Drivers update.");
  else if (activities.length === 0) costs.push("Recording stops until it is back.");
  else
    costs.push(
      `The update stops ${join(
        installation.sortActivities(activities).map(({ name }) => name),
      )} until the Core is back.${installation.describeLeftStopped(activities)}`,
    );
  for (const driver of drivers ?? [])
    if (driver.tasks.length > 0) costs.push(describeDriverCost(driver, route, cores));
  return costs;
};

/** Says what the update does to a Core, or why it cannot update from here. */
export const describePlanned = (core: link.PlannedCore, plan: Plan): Words => {
  const { cores, updated, to } = plan;
  const { name, version, obstacles, hasUnreadLinks } = core;
  const route = link.planRoute(core, cores, updated, to);
  let message = name;
  if (version != null) {
    message += ` ${Version.format(version)}`;
    if (canUpdate(core, to) && !isCurrent(core, to))
      message += ` to ${Version.format(to)}`;
  }
  const sentences = obstacles.map((obstacle) => OBSTACLES[obstacle]);
  if (sentences.length === 0)
    sentences.push(
      ...(canUpdate(core, to)
        ? describeCost(core, route, plan)
        : ["It has this release."]),
    );
  if (route.cutOffBy.length > 0)
    sentences.push(
      `After this, it is out of reach from here until ${namesOf(route.cutOffBy)} ${has(route.cutOffBy)} this release too.`,
    );
  if (hasUnreadLinks && canUpdate(core, to))
    sentences.push("Cores that only it links to can be missing here.");
  return { message, description: sentences.join(" ") };
};

/** Names the Cores whose Drivers cannot be read. Returns null when there are none. */
export const describeUnreadDrivers = (cores: link.PlannedCore[]): string | null => {
  const unread = cores.filter(
    ({ drivers, obstacles }) => drivers == null && obstacles.length === 0,
  );
  if (unread.length === 0) return null;
  return `The Drivers of ${namesOf(unread)} cannot be read from here.`;
};

const isSameMinor = (a: string, b: string): boolean =>
  semver.equal(a, b, { patchIgnored: true });

/**
 * Says that a page from the Core of this Console loads again in the update, which ends
 * the order. Returns null when the page stays, as between two releases of one minor.
 */
export const describeReload = ({ cores, updated, to }: Plan): string | null => {
  const here = cores.find(({ path }) => path.length === 0);
  if (here?.version == null || !updated.includes(here.key)) return null;
  if (isSameMinor(here.version, to)) return null;
  const sentence = `This page loads again when ${here.name} is back.`;
  const isLeft = cores.some((core) => {
    if (!updated.includes(core.key) || (core.drivers ?? []).length === 0) return false;
    const { behind, left } = link.planRoute(core, cores, updated, to);
    return core === here || (behind.length > 0 && left.length === 0);
  });
  return isLeft
    ? `${sentence} To update the Drivers that are left, choose Update Cores again.`
    : sentence;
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
  new_activity: {
    message: "Something started after the check",
    description: "Nothing was asked of it, and it has its earlier release.",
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
  drivers.flatMap(({ driver: { name }, stage, detail = "" }) => {
    if (stage === "later") return `The Driver ${name} updates after the last Core.`;
    if (stage === "left" || stage === "stopped")
      return `The Driver ${name} keeps its release. ${detail}`.trim();
    return [];
  });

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
