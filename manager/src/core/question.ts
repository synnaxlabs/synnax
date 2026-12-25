// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import * as z from "zod";

import type { Snapshot } from "@/core/snapshot";

export const questionZ = z.enum(["stop", "restart", "port"]);
/** What the window asks before a change. */
export type Question = z.infer<typeof questionZ>;

/** @returns whether the question still makes sense. */
export const canAsk = (question: Question, { condition, state }: Snapshot): boolean => {
  if (question !== "port") return condition === "running";
  return condition === "failed" && state?.cause?.type === "port_in_use";
};

/** @returns whether the activity needs a person to start it after the Core starts. */
export const staysStopped = (activity: installation.Activity): boolean =>
  activity.type === "task" && !activity.autoStart;

const describeLeftStopped = (activities: installation.Activity[]): string => {
  const count = activities.filter(staysStopped).length;
  if (count === 0) return "";
  if (count === 1)
    return " After that, one task stays stopped until someone starts it.";
  return ` After that, ${count} tasks stay stopped until someone starts them.`;
};

const countRecordings = (activities: installation.Activity[]): string =>
  `${activities.length} recording${activities.length === 1 ? "" : "s"}`;

export interface Prompt {
  message: string;
  /** What the change does, in full sentences, with code in backticks. */
  detail: string;
}

/** @returns the words of the question. */
export const describeQuestion = (question: Question, { state }: Snapshot): Prompt => {
  const activities = state?.activities ?? [];
  const recording = activities.length > 0;
  switch (question) {
    case "stop":
      return {
        message: recording
          ? `Stop ${countRecordings(activities)} and the Core?`
          : "Stop the Core?",
        detail: `Nothing records while the Core is stopped, and only an administrator can start it again.${describeLeftStopped(activities)}`,
      };
    case "restart":
      return {
        message: recording
          ? `Interrupt ${countRecordings(activities)} to restart the Core?`
          : "Restart the Core?",
        detail: recording
          ? `Recording stops when the Core restarts.${describeLeftStopped(activities)}`
          : "The Core is away for a moment.",
      };
    case "port":
      return {
        message: "Use another port",
        detail:
          "Every Console, script, and Driver that connects to this Core must then use the new port.",
      };
  }
};
