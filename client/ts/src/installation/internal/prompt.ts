// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { State } from "@/installation/types.gen";

/** What records. A Core of a later release can name a type that is unknown here. */
export interface Recording {
  type: string;
  autoStart?: boolean;
}

/** @returns whether the activity needs a person to start it after the Core starts. */
export const staysStopped = ({ type, autoStart }: Recording): boolean =>
  type === "task" && autoStart !== true;

/**
 * @returns the activities, and first the tasks that a person must start again, so that
 * a long list hides none of them.
 */
export const sortActivities = <R extends Recording>(activities: R[]): R[] =>
  activities.toSorted((a, b) => Number(staysStopped(b)) - Number(staysStopped(a)));

/**
 * @returns what stays stopped after a restart, as a sentence after a space, or nothing
 * when each activity starts again by itself.
 */
export const describeLeftStopped = (activities: Recording[]): string => {
  const count = activities.filter(staysStopped).length;
  if (count === 0) return "";
  if (count === 1)
    return " After that, one task stays stopped until someone starts it.";
  return ` After that, ${count} tasks stay stopped until someone starts them.`;
};

/** @returns the number of activities in words, such as "2 recordings". */
export const countRecordings = (activities: Recording[]): string =>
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

/** @returns what a restart or an update costs while nothing records. */
export const describePause = (name?: string): string =>
  name == null
    ? "Recording stops until the Core is back."
    : `Recording on ${name} stops until it is back.`;

/**
 * @param activities - What the Core records now.
 * @param name - The name of the Core, where a person could mean another one.
 * @returns the question before a restart of a Core with the given activities.
 */
export const describeRestart = (activities: Recording[], name?: string): Prompt => {
  const core = name ?? "the Core";
  if (activities.length === 0)
    return {
      message: `Restart ${core}?`,
      detail: describePause(name),
    };
  return {
    message: `Interrupt ${countRecordings(activities)} to restart ${core}?`,
    detail: `Recording stops when ${core} restarts.${describeLeftStopped(activities)}`,
  };
};

/** @returns what to say about a Core that saves nothing, because its disk is full. */
export const describeDiskFull = ({ data }: Pick<State, "data">): Prompt => ({
  message: "Data is not being saved",
  detail: `The disk that holds \`${data}\` is full. Live values and control still work. Free space on that disk, but change nothing in the folder. Saving then starts again by itself.`,
});
