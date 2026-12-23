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
]);
/** A change of the Core that a person can ask for. */
export type Change = z.infer<typeof changeZ>;

export const requestZ = z.object({
  change: changeZ,
  /** Why the change failed. Absent while the system works on it. */
  error: z.string().optional(),
});
/** The last change that a person asked for. */
interface Request extends z.infer<typeof requestZ> {}

const FAILURES: Record<Change["type"], string> = {
  start: "Failed to start the Core",
  stop: "Failed to stop the Core",
  restart: "Failed to restart the Core",
  set_port: "Failed to change the port",
};

/** @returns one short line that says that the change failed. */
export const describeFailure = ({ type }: Change): string => FAILURES[type];
