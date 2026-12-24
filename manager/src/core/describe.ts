// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import type { Status } from "@synnaxlabs/lyra/status";
import { type TimeStamp, url } from "@synnaxlabs/x";

import { startSentence, toSentence } from "@/core/sentence";
import type { Condition, Snapshot } from "@/core/snapshot";

/** @returns the host and port that a person types to reach the Core. */
export const formatAddress = ({ host, port }: installation.Address): string =>
  url.formatAddress(host, port);

// The tooltip of the icon has the same words, in `src-tauri/src/tray.rs`.
const TITLES: Record<Condition, string> = {
  running: "Running",
  starting: "Starting",
  stopping: "Stopping",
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
    case "data_refused":
      // The message of this cause already says what to do.
      return {
        reason: "This version can't open its data",
        detail: toSentence(cause.message),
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
        reason: startSentence(cause.message),
        detail: `The Core ended with an error. To continue, ${retry}. If the error comes back, send it to your administrator.`,
        error: cause.message,
      };
  }
};

const formatTime = (time: TimeStamp): string => time.toString("dateTime", "local");

const describeReason = ({ condition, state, hold }: Snapshot): Reason => {
  switch (condition) {
    case "running":
      return { reason: "", detail: "" };
    case "starting": {
      const reason = state == null ? "This can take a moment" : STEPS[state.step];
      return { reason, detail: reason };
    }
    case "stopping":
      return { reason: "Saving what is left", detail: "Saving what is left" };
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
        detail: "Nothing records until someone starts the Core.",
      };
    case "crashed": {
      const { reason, detail, error } =
        state?.cause == null
          ? {
              reason: "No cause was found",
              detail:
                "Start the Core again. If it stops again, tell your administrator.",
              error: undefined,
            }
          : describeCause(state.cause, "start the Core");
      const since =
        state == null
          ? ""
          : `Nothing has recorded since ${formatTime(state.updated)}. `;
      return { reason, detail: `${since}${detail}`, error };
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

/** @returns the words that every surface of the tool shows for the snapshot. */
export const describe = (snapshot: Snapshot): Description => ({
  variant: VARIANTS[snapshot.condition],
  title: TITLES[snapshot.condition],
  ...describeReason(snapshot),
});
