// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { zod } from "@synnaxlabs/x";
import * as z from "zod";

export const changeZ = z.discriminatedUnion("type", [
  z.object({ type: z.literal("start") }),
  z.object({ type: z.literal("stop") }),
  z.object({ type: z.literal("restart") }),
  z.object({ type: z.literal("set_port"), port: zod.uint16 }),
  /** Makes other computers use TLS, or ends that. */
  z.object({ type: z.literal("set_encryption"), on: z.boolean() }),
  /** Lets other computers connect, through Windows Firewall too, or ends that. */
  z.object({ type: z.literal("set_other_computers"), on: z.boolean() }),
  /** Lets the Console update the Core, or ends that. The Core does not restart. */
  z.object({ type: z.literal("set_console_updates"), on: z.boolean() }),
  z.object({ type: z.literal("log") }),
  z.object({ type: z.literal("support_file") }),
  /** Installs a release now, or once nothing records. */
  z.object({
    type: z.literal("update"),
    version: z.string(),
    whenIdle: z.boolean(),
  }),
  /** Installs the file that the person chose. */
  z.object({ type: z.literal("update_file"), whenIdle: z.boolean() }),
  /** Installs the update that waits now. */
  z.object({ type: z.literal("resume_update") }),
  z.object({ type: z.literal("cancel_update") }),
  /** Lets the Core install the version that failed again. */
  z.object({ type: z.literal("retry_update") }),
  /** Undoes the last update. */
  z.object({ type: z.literal("go_back") }),
  /**
   * Sets the first password. The password itself is never a part of a change, because
   * the snapshot shows each one.
   */
  z.object({ type: z.literal("setup") }),
  /** Removes the Core and this tool. Only macOS has it. */
  z.object({ type: z.literal("uninstall") }),
]);
/** What a person can ask of the Core: a change, its log, or a support file. */
export type Change = z.infer<typeof changeZ>;

/** What a person asked for last. */
export const requestZ = z.object({
  change: changeZ,
  /** Why the change failed. Absent while the system works on it. */
  error: z.string().optional(),
});

const FAILURES: Record<Change["type"], string> = {
  start: "Failed to start the Core",
  stop: "Failed to stop the Core",
  restart: "Failed to restart the Core",
  set_port: "Failed to change the port",
  set_encryption: "Failed to change the encryption",
  set_other_computers: "Failed to change who can connect",
  set_console_updates: "Failed to change updates from the Console",
  log: "Failed to open the log",
  support_file: "Failed to save the support file",
  update: "Failed to update the Core",
  update_file: "Failed to update the Core",
  resume_update: "Failed to update the Core",
  cancel_update: "Failed to cancel the update",
  retry_update: "Failed to allow the version again",
  go_back: "Failed to go back",
  setup: "Failed to set the password",
  uninstall: "Failed to uninstall the Core",
};

/** @returns one short line that says that the change failed. */
export const describeFailure = ({ type }: Change): string => FAILURES[type];
