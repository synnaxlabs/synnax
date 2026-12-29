// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { TimeSpan } from "@synnaxlabs/x";

import type { Condition, Snapshot } from "@/core/snapshot";

/** @returns whether the data of the Core moves to another folder now. */
export const isMoving = ({ move }: Snapshot): boolean =>
  move != null && move.phase !== "done" && move.phase !== "failed";

const SETTLED = new Set<Condition>(["running", "held", "stopped", "crashed", "failed"]);

/**
 * @returns whether nothing changes the Core now, so a change such as a move can start.
 * The Core still runs while the updater downloads an update that then waits, and while
 * its data is copied.
 */
export const isSettled = (snapshot: Snapshot): boolean =>
  SETTLED.has(snapshot.condition) &&
  snapshot.update?.phase !== "running" &&
  !isMoving(snapshot);

export interface Progress {
  /** How far the work is, from 0 to 100. */
  value: number;
  label: string;
}

// The speed of the first seconds tells little about the rest.
const MIN_ELAPSED = TimeSpan.seconds(10);

/** @returns how far a move that goes on is. */
export const measureMove = ({
  phase,
  copied,
  total,
  started,
  updated,
  older,
}: installation.Move): Progress => {
  if (phase === "switching")
    return {
      value: 100,
      label: older
        ? "Starting this Core with the data"
        : "Changing the Core to the new folder",
    };
  if (total.valueOf() === 0) return { value: 0, label: "Getting ready to copy" };
  const part = copied.valueOf() / total.valueOf();
  const label = `${copied.toString("semantic")} of ${total.toString("semantic")} copied`;
  const elapsed = updated.span(started);
  if (part === 0 || part >= 1 || elapsed.valueOf() < MIN_ELAPSED.valueOf())
    return { value: 100 * part, label };
  const minutes = Math.ceil((elapsed.minutes * (1 - part)) / part);
  const left = TimeSpan.minutes(minutes).toString("semantic");
  return { value: 100 * part, label: `${label}, about ${left} left` };
};
