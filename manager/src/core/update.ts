// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";

import type { Check } from "@/core/checks";
import { isMoving } from "@/core/move";
import type { Condition, Snapshot } from "@/core/snapshot";

/** @returns the steps of an update that is on, and how far it is. */
export const listUpdateSteps = (update: installation.Update): Check[] => {
  const stages = installation.listUpdateStages(update);
  const at = stages.findIndex(({ key }) => key === update.step);
  return stages.map(({ key, label }, i) => {
    if (i === at) return { label, outcome: "active" };
    if (i > at) return { label, outcome: "skipped" };
    // The updater puts the old version back when the new one does not work.
    const failed = update.step === "restore" && key === "start";
    return { label, outcome: failed ? "failed" : "passed" };
  });
};

const UPDATABLE = new Set<Condition>(["running", "stopped", "crashed", "failed"]);

/** @returns whether an update or its undo can start now. */
export const canUpdate = (snapshot: Snapshot): boolean =>
  UPDATABLE.has(snapshot.condition) &&
  // The Core still runs while the updater downloads an update that then waits, and
  // while the data moves.
  snapshot.update?.phase !== "running" &&
  !isMoving(snapshot);

/** @returns whether an update waits until nothing records. */
export const isUpdateWaiting = ({ update }: Snapshot): boolean =>
  update?.phase === "waiting";
