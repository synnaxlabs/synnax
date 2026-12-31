// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  countRecordings,
  describeLeftStopped,
  describePause,
  type Prompt,
} from "@/installation/internal/prompt";
import type { Activity, Update, UpdateStep } from "@/installation/types.gen";

/**
 * @returns what an update interrupts when it starts now, as sentences before a space,
 * or nothing when nothing records.
 */
export const describeInterruption = (activities: Activity[]): string =>
  activities.length === 0
    ? ""
    : `An update now interrupts ${countRecordings(activities)}.${describeLeftStopped(activities)} `;

/**
 * @param name - The name of the Core, where a person could mean another one.
 * @returns the question before an update of a Core with the given activities from one
 * version to another.
 */
export const describeUpdate = (
  from: string,
  to: string,
  activities: Activity[],
  name?: string,
): Prompt => {
  let cost = describeInterruption(activities);
  // Without a name, the Core can be one that is stopped already.
  if (cost === "" && name != null) cost = `${describePause(name)} `;
  return {
    message: `Update${name == null ? "" : ` ${name}`} from ${from} to ${to}?`,
    detail: `${cost}The Core backs up its settings, users, and channels first. If the update fails, ${from} comes back by itself. The backup does not include recorded data, which stays where it is.`,
  };
};

/** @returns what an update waits for while the activities record. */
export const describeWait = ([first, second, ...rest]: Activity[]): string => {
  if (first == null) return "Nothing is recording, so it starts soon";
  if (second == null) return `Waits for ${first.name}`;
  const others = rest.length === 0 ? second.name : `${rest.length + 1} more`;
  return `Waits for ${first.name} and ${others}`;
};

/** One step of an update or its undo. */
export interface UpdateStage {
  key: UpdateStep;
  label: string;
  /** What the updater does in the step, inside a sentence. */
  doing: string;
}

const STOP: UpdateStage = {
  key: "stop",
  label: "Stop the Core",
  doing: "stopping the Core",
};

/** @returns the steps of an update or its undo, in order. */
export const listUpdateStages = ({ undo, from, to, step }: Update): UpdateStage[] => {
  if (undo) {
    const version = to ?? "the earlier version";
    return [
      STOP,
      {
        key: "install",
        label: `Put ${version} and its settings back`,
        doing: `installing ${version}`,
      },
      { key: "start", label: "Start the Core", doing: "starting the Core" },
    ];
  }
  const stages: UpdateStage[] = [
    {
      key: "download",
      label: "Get the new version and check its signature",
      doing: "getting the new version",
    },
    STOP,
    { key: "install", label: "Install the new version", doing: "installing" },
    {
      key: "start",
      label: "Back up and update the settings",
      doing: "updating the settings",
    },
  ];
  if (step === "restore")
    stages.push({
      key: "restore",
      label: `Put ${from} back`,
      doing: `putting ${from} back`,
    });
  return stages;
};

/** How far an update is. */
export interface UpdateProgress {
  /** From 0 to 100. */
  value: number;
  /** The step that is on, in one short line. */
  label: string;
}

/** @returns how far an update that is on is. */
export const measureUpdate = (update: Update): UpdateProgress => {
  const stages = listUpdateStages(update);
  const at = stages.findIndex(({ key }) => key === update.step);
  return {
    value: ((at + 0.5) / stages.length) * 100,
    label: `Step ${at + 1} of ${stages.length}: ${stages[at]?.doing}`,
  };
};

/** @returns one short line that says that the update failed. */
export const describeUpdateFailure = ({ undo, to }: Update): string => {
  if (undo) return to == null ? "Failed to go back" : `Failed to go back to ${to}`;
  return to == null ? "Failed to update the Core" : `Failed to update to ${to}`;
};
