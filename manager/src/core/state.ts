// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

const baseActivityZ = z.object({ name: z.string(), started: TimeStamp.z });

export const activityZ = z.discriminatedUnion("type", [
  baseActivityZ.extend({
    type: z.literal("task"),
    /** Whether the task starts again by itself when its Driver starts. */
    autoStart: z.boolean(),
  }),
  baseActivityZ.extend({ type: z.literal("writer") }),
]);
/** One thing that a stop of the Core interrupts. */
export type Activity = z.infer<typeof activityZ>;

export const stateZ = installation.stateZ.extend({
  activities: activityZ.array(),
  /** The path of the folder that holds the data. Empty when the Core has none. */
  data: z.string().optional(),
});
/** What the Core tells the users of its own computer. */
export interface State extends z.infer<typeof stateZ> {}
