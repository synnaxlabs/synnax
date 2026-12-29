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

import { type Change, requestZ } from "@/core/change";

export const conditionZ = z.enum([
  "running",
  "starting",
  "stopping",
  // The updater changes the version of the Core.
  "updating",
  // The Core is stopped while its data moves to another folder.
  "moving",
  // An administrator stopped the Core, so only an administrator can start it.
  "held",
  "stopped",
  // The Core ended without a stop.
  "crashed",
  // The Core ends each time that it starts.
  "failed",
  // The system did not answer, or its answer does not match the state of the Core.
  "unknown",
]);
/** What the Core on this computer does now. */
export type Condition = z.infer<typeof conditionZ>;

// During an update, a newer Core can write what this version of the tool does not know.
// The tool then still shows the condition, which its own native side finds.
const readable = <S extends z.ZodType>(schema: S) =>
  schema.optional().catch(({ issues }) => {
    console.error("failed to read a part of the state of the Core", issues);
    return undefined;
  });

const stateZ = installation.stateZ.extend({
  setup: installation.setupZ
    .extend({
      /**
       * Whether the password of the user came with the data of an older Core, and is
       * the one that each Core up to 0.62 started with.
       */
      shared: z.boolean().optional(),
    })
    .optional(),
});

/** What the Core wrote last. */
export interface State extends z.infer<typeof stateZ> {}

const moveZ = installation.moveZ.extend({
  /** Whether the data comes from an older Core that a person started by hand. */
  older: z.boolean().optional(),
});
/** The last move of the data, or the last copy of the data of an older Core. */
export interface Move extends z.infer<typeof moveZ> {}

export const snapshotZ = z.object({
  condition: conditionZ,
  /**
   * What the Core wrote last. Absent when it never wrote, or when that no longer
   * counts.
   */
  state: readable(stateZ),
  hold: readable(installation.holdZ),
  /** The last update, while it waits, goes on, or has an error to show. */
  update: readable(installation.updateZ),
  /**
   * The version that the Core refuses until an administrator allows it again, also once
   * the person dismissed the update that failed.
   */
  refused: z.string().optional(),
  /** The version of the newest release, when it is newer than the Core. */
  latest: z.string().optional(),
  /** How the check for a new release goes, when a person asked for it. */
  check: z.enum(["checking", "done", "failed"]).optional(),
  /** The name of the file for an update that the person chose last. */
  file: z.string().optional(),
  /** The last move of the data, while it goes on or has a result to show. */
  move: readable(moveZ),
  /** The path of the new folder for the data that the person chose last. */
  folder: z.string().optional(),
  /** Absent once the change is done, or when the person declined it. */
  request: requestZ.optional(),
  /** Whether the user hid the icon of the tool. */
  iconHidden: z.boolean(),
  /**
   * Whether Windows Firewall has the rules of the Core, which let in other computers.
   * Absent on macOS, and when the tool cannot tell.
   */
  firewallOpen: z.boolean().optional(),
  /** Whether FileVault holds the start of this Mac until a person logs in. */
  fileVault: z.boolean(),
});
/** What the tool knows about the Core on this computer. */
export interface Snapshot extends z.infer<typeof snapshotZ> {}

/** @returns whether the Core works but saves nothing, because its disk is full. */
export const isDiskFull = ({ condition, state }: Snapshot): boolean =>
  condition === "running" && state?.diskFull === true;

/** @returns whether a Core that works still has the password that it made itself. */
export const isSetupLeft = ({ condition, state }: Snapshot): boolean =>
  condition === "running" && state?.setup != null;

/** @returns whether the system works on a change, so that another one must wait. */
export const isWaiting = ({ request }: Snapshot): boolean =>
  request != null && request.error == null;

/** @returns whether the system asks for an administrator before it does the change. */
export const needsAdministrator = (
  { type }: Change,
  { condition }: Snapshot,
): boolean => {
  switch (type) {
    case "restart":
    case "log":
    case "support_file":
      return false;
    case "start":
      return condition === "held";
    default:
      return true;
  }
};
