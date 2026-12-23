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
  state: installation.stateZ.optional(),
  hold: installation.holdZ.optional(),
});
/** What the tool knows about the Core on this computer. */
export interface Snapshot extends z.infer<typeof snapshotZ> {}
