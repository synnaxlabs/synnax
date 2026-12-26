// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Activity, State } from "@/installation/types.gen";

/** @returns whether the activity needs a person to start it after the Core starts. */
export const staysStopped = (activity: Activity): boolean =>
  activity.type === "task" && !activity.autoStart;

/**
 * @returns what stays stopped after a restart, as a sentence after a space, or nothing
 * when each activity starts again by itself.
 */
export const describeLeftStopped = (activities: Activity[]): string => {
  const count = activities.filter(staysStopped).length;
  if (count === 0) return "";
  if (count === 1)
    return " After that, one task stays stopped until someone starts it.";
  return ` After that, ${count} tasks stay stopped until someone starts them.`;
};

/** @returns the number of activities in words, such as "2 recordings". */
export const countRecordings = (activities: Activity[]): string =>
  `${activities.length} recording${activities.length === 1 ? "" : "s"}`;

/** The words of a question before a change of the Core, or of a problem that it has. */
export interface Prompt {
  message: string;
  /**
   * What the change does, or what the problem means and how to fix it, in full
   * sentences, with code in backticks.
   */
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

/** @returns what to say about a Core that saves nothing, because its disk is full. */
export const describeDiskFull = ({ data }: Pick<State, "data">): Prompt => ({
  message: "Data is not being saved",
  detail: `The disk that holds \`${data}\` is full. Live values and control still work. Free space on that disk, but change nothing in the folder. Saving then starts again by itself.`,
});
