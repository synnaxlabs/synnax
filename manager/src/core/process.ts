// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";

import { describeFailure } from "@/core/change";
import { isMoving, measureMove, type Progress } from "@/core/move";
import type { Snapshot } from "@/core/snapshot";

export interface Process {
  key: "update" | "move";
  /** How far the process is, while it goes on. */
  progress?: Progress;
  /** Says that the process failed, in one line. */
  failure?: string;
}

/** @returns each update and move that goes on or failed. */
export const listProcesses = (snapshot: Snapshot): Process[] => {
  const { condition, update, move } = snapshot;
  const processes: Process[] = [];
  if (update?.phase === "failed")
    processes.push({
      key: "update",
      failure: installation.describeUpdateFailure(update),
    });
  else if (condition === "updating" && update != null)
    processes.push({ key: "update", progress: installation.measureUpdate(update) });
  if (move?.phase === "failed")
    processes.push({ key: "move", failure: describeFailure({ type: "move" }) });
  else if (move != null && isMoving(snapshot))
    processes.push({ key: "move", progress: measureMove(move) });
  return processes;
};
