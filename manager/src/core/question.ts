// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import * as z from "zod";

import { formatTime } from "@/core/describe";
import type { Snapshot } from "@/core/snapshot";
import { canUpdate, isUpdateWaiting } from "@/core/update";

export const questionZ = z.enum([
  "stop",
  "restart",
  "port",
  "update",
  "update_file",
  "resume_update",
  "go_back",
  "uninstall",
]);
/** What the window asks before a change. */
export type Question = z.infer<typeof questionZ>;

/** @returns whether the question still makes sense. */
export const canAsk = (question: Question, snapshot: Snapshot): boolean => {
  const { condition, state, latest, update } = snapshot;
  switch (question) {
    case "stop":
    case "restart":
      return condition === "running";
    case "port":
      return condition === "failed" && state?.cause?.type === "port_in_use";
    case "update":
      return canUpdate(snapshot) && latest != null;
    case "update_file":
      return canUpdate(snapshot);
    case "resume_update":
      return canUpdate(snapshot) && isUpdateWaiting(snapshot);
    case "go_back":
      return canUpdate(snapshot) && state?.goBack != null;
    case "uninstall":
      return (
        ["running", "held", "stopped", "crashed", "failed"].includes(condition) &&
        update?.phase !== "running"
      );
  }
};

/** @returns the activities that the change behind the question interrupts. */
export const listInterrupted = (
  question: Question,
  { condition, state }: Snapshot,
): installation.Activity[] =>
  question === "port" || condition !== "running" ? [] : (state?.activities ?? []);

const BACKUP = "The Core backs up its settings, users, and channels first.";
const KEPT = "The backup does not include recorded data, which stays where it is.";

const describeGoBack = (goBack?: installation.GoBack): string => {
  if (goBack == null) return "";
  const { version, created, losesTelemetry, removesTool } = goBack;
  const since = `since the update on ${formatTime(created)}`;
  const lost = losesTelemetry
    ? `Everything recorded ${since} is lost, and so are the changes to settings, users, and channels.`
    : `The changes to settings, users, and channels ${since} are lost. Recorded data stays where it is.`;
  const tool = removesTool
    ? ` Version ${version} does not have this tool, so the icon and this window go away.`
    : "";
  return `${lost}${tool}`;
};

/** @returns the words of the question, with code in backticks. */
export const describeQuestion = (
  question: Question,
  snapshot: Snapshot,
): installation.Prompt => {
  const { state, latest, file, update } = snapshot;
  const activities = state?.activities ?? [];
  const version = state?.version ?? "the old version";
  switch (question) {
    case "stop":
      return installation.describeStop(activities);
    case "restart":
      return installation.describeRestart(activities);
    case "port":
      return {
        message: "Use another port",
        detail:
          "Every Console, script, and Driver that connects to this Core must then use the new port.",
      };
    case "update":
    case "resume_update":
      return {
        message: `Update from ${version} to ${question === "update" ? latest : (update?.to ?? "the new version")}?`,
        detail: `${BACKUP} If the update fails, ${version} comes back by itself. ${KEPT}`,
      };
    case "update_file":
      return {
        message: "Update the Core from this file?",
        detail: `\`${file ?? "The file"}\` installs only with the signature of Synnax. ${BACKUP} If the update fails, ${version} comes back by itself.`,
      };
    case "go_back":
      return {
        message: `Go back to ${state?.goBack?.version ?? "the earlier version"}?`,
        detail: describeGoBack(state?.goBack),
      };
    case "uninstall":
      return {
        message:
          activities.length > 0
            ? `Stop ${installation.countRecordings(activities)} and uninstall the Core?`
            : "Uninstall the Core?",
        detail:
          "The Core, its icon, and this window go away. Its data, settings, and logs stay on this Mac, and a new install uses them again.",
      };
  }
};
