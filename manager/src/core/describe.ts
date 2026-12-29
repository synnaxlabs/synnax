// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import type { Status } from "@synnaxlabs/lyra/status";
import { strings, type TimeStamp, url } from "@synnaxlabs/x";

import { isMoving } from "@/core/move";
import { awaitsOlder, isPasswordShared } from "@/core/older";
import {
  type Condition,
  isDiskFull,
  isSetupLeft,
  type Snapshot,
} from "@/core/snapshot";

/** @returns the host and port that a person types to reach the Core. */
export const formatAddress = ({
  host,
  networkHost,
  port,
  loopback,
}: installation.Address): string =>
  // Another computer cannot use the address, so it must not look like it can.
  url.formatAddress(loopback ? "localhost" : (networkHost ?? host), port);

// The tooltip of the icon has the same words, in `src-tauri/src/tray.rs`.
const TITLES: Record<Condition, string> = {
  running: "Running",
  starting: "Starting",
  stopping: "Stopping",
  updating: "Updating",
  moving: "Moving data",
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
  updating: "loading",
  moving: "loading",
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
  serve: "Serving clients",
};

interface Reason {
  /** Why, in one short line. Empty when the title says it all. */
  reason: string;
  /**
   * Why and what to do now, in full sentences, with code in backticks. Empty when the
   * title says it all.
   */
  detail: string;
  /** The text of the error, when only that text explains it. */
  error?: string;
}

/** @param retry - What the person does once the cause is gone. */
const describeCause = (cause: installation.Cause, retry: string): Reason => {
  switch (cause.type) {
    case "port_in_use": {
      const { program, port } = cause;
      const name = program == null ? "Another program" : `\`${program}\``;
      return {
        reason: `${program ?? "Another program"} is using port ${port}`,
        detail: `${name} is using port ${port}. Close it, then ${retry}. If you need both, give the Core another port.`,
      };
    }
    case "disk_full":
      return {
        reason: "The disk is full",
        detail: `The disk is full. Free some space, then ${retry}.`,
      };
    case "data_locked":
      return {
        reason: "Another program is using its data",
        detail: `Another program is using its data, often a second Core in a terminal. Close it, then ${retry}.`,
      };
    case "data_missing":
      return {
        reason: "Its data folder is not there",
        detail: `The folder with its data is not there. Connect the disk that holds it, then ${retry}.`,
      };
    case "data_refused":
      // The message of this cause already says what to do.
      return {
        reason: "This version can't open its data",
        detail: strings.completeSentence(cause.message),
      };
    case "config_invalid":
      return {
        reason: "A setting is wrong",
        detail: "An administrator must correct a setting before the Core can start.",
        error: cause.message,
      };
    case "certificate_invalid":
      return {
        reason: "Its certificate can't be used",
        detail: "An administrator must replace its certificate before it can start.",
        error: cause.message,
      };
    case "driver_unavailable":
      return {
        reason: "The Driver can't load",
        detail: "The Driver in this version of the Core can't load on this computer.",
        error: cause.message,
      };
    case "other":
      return {
        reason: strings.startSentence(cause.message),
        detail: `The Core ended with an error. To continue, ${retry}. If the error comes back, send it to your administrator.`,
        error: cause.message,
      };
  }
};

/** @returns the time as the person reads it. */
export const formatTime = (time: TimeStamp): string =>
  time.toString("dateTime", "local");

const describeUpdate = ({ from, step, undo }: installation.Update): Reason => {
  // The panel shows the step instead of a reason.
  const reason = "";
  if (undo)
    return { reason, detail: "Nothing records until the earlier version starts." };
  if (step === "restore")
    return {
      reason,
      detail: `The new version does not work. Nothing records until ${from} starts.`,
    };
  const now =
    step === "download"
      ? "The Core still records until the next step."
      : "Nothing records during the update.";
  return { reason, detail: `${now} If a step fails, ${from} comes back by itself.` };
};

const describeReason = (snapshot: Snapshot): Reason => {
  const { condition, state, hold, update } = snapshot;
  switch (condition) {
    case "running":
      if (!isSetupLeft(snapshot)) return { reason: "", detail: "" };
      if (isPasswordShared(snapshot))
        return {
          reason: "One step left: choose a password",
          detail: `One step left: the user \`${state?.setup?.username}\` still has the password that every older Core started with. Choose a new one, and use it in your scripts too.`,
        };
      return {
        reason: "One step left: finish the setup",
        detail: `One step left: choose a password for the user \`${state?.setup?.username}\`. Then the Console opens in your browser, where you log in and add your license.`,
      };
    case "starting": {
      const reason = state == null ? "This can take a moment" : STEPS[state.step];
      return { reason, detail: reason };
    }
    case "stopping":
      return { reason: "Saving what is left", detail: "Saving what is left" };
    case "updating":
      if (update != null) return describeUpdate(update);
      return { reason: "This can take a moment", detail: "This can take a moment" };
    case "moving":
      // The panel shows the progress instead of a reason.
      return { reason: "", detail: "Nothing records during this part of the move." };
    case "held": {
      const who = hold == null ? "An administrator" : `\`${hold.user}\``;
      const when = hold == null ? "" : `, ${formatTime(hold.created)}`;
      return {
        reason: `By ${hold?.user ?? "an administrator"}${when}`,
        detail: `${who} stopped it on purpose${when}. Ask before you start it.`,
      };
    }
    case "stopped":
      return {
        reason: "Nothing is recording",
        detail: isMoving(snapshot)
          ? "Nothing records until someone starts the Core or the copy of its data is done."
          : "Nothing records until someone starts the Core.",
      };
    case "crashed": {
      const described =
        state?.cause == null
          ? {
              reason: "No cause was found",
              detail:
                "Start the Core again. If it stops again, tell your administrator.",
            }
          : describeCause(state.cause, "start the Core");
      const since =
        state == null
          ? ""
          : `Nothing has recorded since ${formatTime(state.updated)}. `;
      return { ...described, detail: `${since}${described.detail}` };
    }
    case "failed":
      if (state?.cause != null) return describeCause(state.cause, "try again");
      return {
        reason: "No cause was found",
        detail: "Try again. If it fails again, tell your administrator.",
      };
    case "unknown":
      return {
        reason: "The system did not answer",
        detail:
          "The system did not answer, but the Core may still be recording. Open the Console to check before you change anything.",
      };
  }
};

export interface Description extends Reason {
  variant: Status.Variant;
  /** What the Core does, in one or two words. */
  title: string;
}

const describeTitle = ({ condition, update }: Snapshot): string => {
  const title = TITLES[condition];
  if (condition !== "updating" || update == null) return title;
  const { from, to, step, undo } = update;
  if (step === "restore") return `Going back to ${from}`;
  if (to == null) return title;
  return undo ? `Going back to ${to}` : `${title} to ${to}`;
};

/** @returns the words that every surface of the tool shows for the snapshot. */
export const describe = (snapshot: Snapshot): Description => {
  const { condition, state } = snapshot;
  if (state != null && isDiskFull(snapshot)) {
    const { message, detail } = installation.describeDiskFull(state);
    // The panel shows the detail instead of a reason, because it says what to do.
    return { variant: "error", title: message, reason: "", detail };
  }
  if (awaitsOlder(snapshot))
    return {
      variant: "loading",
      title: "Copying data",
      // The panel shows the progress instead of a reason.
      reason: "",
      detail: "Nothing records until the copy is done.",
    };
  return {
    variant: VARIANTS[condition],
    title: describeTitle(snapshot),
    ...describeReason(snapshot),
  };
};

/** @returns the name of the Core with its version, once the Core wrote one. */
export const formatName = (state: Snapshot["state"]): string =>
  state == null ? "Synnax Core" : `Synnax Core ${state.version}`;
