// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Activity } from "@/installation/types.gen";

/** @returns whether the activity needs a person to start it after the Core starts. */
export const staysStopped = (activity: Activity): boolean =>
  activity.type === "task" && !activity.autoStart;

const describeLeftStopped = (activities: Activity[]): string => {
  const count = activities.filter(staysStopped).length;
  if (count === 0) return "";
  if (count === 1)
    return " After that, one task stays stopped until someone starts it.";
  return ` After that, ${count} tasks stay stopped until someone starts them.`;
};

const countRecordings = (activities: Activity[]): string =>
  `${activities.length} recording${activities.length === 1 ? "" : "s"}`;

/** The words of a question before a change of the Core. */
export interface Prompt {
  message: string;
  /** What the change does, in full sentences. */
  detail: string;
}

/** @returns the question before a stop of a Core with the given activities. */
export const describeStop = (activities: Activity[]): Prompt => ({
  message:
    activities.length > 0
      ? `Stop ${countRecordings(activities)} and the Core?`
      : "Stop the Core?",
  detail: `Nothing records while the Core is stopped, and only an administrator can start it again.${describeLeftStopped(activities)}`,
});

/** @returns the question before a restart of a Core with the given activities. */
export const describeRestart = (activities: Activity[]): Prompt =>
  activities.length > 0
    ? {
        message: `Interrupt ${countRecordings(activities)} to restart the Core?`,
        detail: `Recording stops when the Core restarts.${describeLeftStopped(activities)}`,
      }
    : { message: "Restart the Core?", detail: "The Core is away for a moment." };
