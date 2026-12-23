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
import { stateZ } from "@/core/state";

export const conditionZ = z.enum([
  "running",
  "starting",
  "stopping",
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

export const snapshotZ = z.object({
  /** The name of this computer. */
  host: z.string(),
  condition: conditionZ,
  /** What the Core wrote last. Absent when it never wrote, or no longer counts. */
  state: stateZ.optional(),
  hold: installation.holdZ.optional(),
  /** Absent once the change is done, or when the person declined it. */
  request: requestZ.optional(),
  /** Whether the user hid the icon of the tool. */
  iconHidden: z.boolean(),
  /** Whether FileVault holds the start of this Mac until a person logs in. */
  fileVault: z.boolean(),
});
/** What the tool knows about the Core on this computer. */
export interface Snapshot extends z.infer<typeof snapshotZ> {}

/** @returns whether the system works on a change, so that another one must wait. */
export const isWaiting = ({ request }: Snapshot): boolean =>
  request != null && request.error == null;

/** @returns whether the system asks for an administrator before it does the change. */
export const needsAdministrator = (
  { type }: Change,
  { condition }: Snapshot,
): boolean => type !== "start" || condition === "held";
