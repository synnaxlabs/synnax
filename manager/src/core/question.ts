// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import * as z from "zod";

import { formatTime } from "@/core/describe";
import type { Snapshot } from "@/core/snapshot";
import { canUpdate, isUpdateWaiting } from "@/core/update";

export const questionZ = z.enum([
  "stop",
  "restart",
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
  const { condition, state, latest, refused, update } = snapshot;
  switch (question) {
    case "stop":
    case "restart":
      return condition === "running";
    case "update":
      return canUpdate(snapshot) && latest != null && latest !== refused;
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

/** @returns the activities that a stop or a restart of the Core interrupts now. */
export const listInterrupted = ({
  condition,
  state,
}: Snapshot): installation.Activity[] =>
  condition === "running" ? installation.sortActivities(state?.activities ?? []) : [];

const BACKUP = "The Core backs up its settings, users, and channels first.";

const describeGoBack = ({ state }: Snapshot): string => {
  if (state?.goBack == null) return "";
  const { version, created, losesTelemetry, removesTool } = state.goBack;
  const since = `since the update on ${formatTime(created)}`;
  const lost = losesTelemetry
    ? `Everything recorded ${since} is lost, and so are the changes to settings, users, and channels.`
    : `The changes to settings, users, and channels ${since} are lost. Recorded data stays where it is.`;
  if (!removesTool) return lost;
  // Version 0.62 serves every network when the file names some. The Core reports no
  // listener for a file with several networks or several listeners.
  let opens = "";
  if (state.settings != null && state.settings.listener == null)
    opens =
      " It also ignores each limit to some networks in the settings file, so computers on every network can then connect.";
  else if (state.settings?.listener?.networks.includes("/") === true)
    opens =
      " It also ignores the networks in the settings, so computers on every network can connect.";
  return `${lost} Version ${version} does not have this tool, so the icon and this window go away.${opens}`;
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
      return {
        message:
          activities.length > 0
            ? `Stop ${installation.countRecordings(activities)} and the Core?`
            : "Stop the Core?",
        detail: `Nothing records while the Core is stopped, and only an administrator can start it again.${installation.describeLeftStopped(activities)}`,
      };
    case "restart":
      return installation.describeRestart(activities);
    case "update":
    case "resume_update": {
      const to = question === "update" ? latest : update?.to;
      return installation.describeUpdate(
        version,
        to ?? "the new version",
        listInterrupted(snapshot),
      );
    }
    case "update_file":
      return {
        message: "Update the Core from this file?",
        detail: `${installation.describeInterruption(listInterrupted(snapshot))}\`${file ?? "The file"}\` installs only with the signature of Synnax. ${BACKUP} If the update fails, ${version} comes back by itself.`,
      };
    case "go_back":
      return {
        message: `Go back to ${state?.goBack?.version ?? "the earlier version"}?`,
        detail: describeGoBack(snapshot),
      };
    case "uninstall": {
      const interrupted = listInterrupted(snapshot);
      return {
        message:
          interrupted.length > 0
            ? `Stop ${installation.countRecordings(interrupted)} and uninstall the Core?`
            : "Uninstall the Core?",
        detail:
          "The Core, its icon, and this window go away. Its data, settings, and logs stay on this Mac, and a new install uses them again.",
      };
    }
  }
};
