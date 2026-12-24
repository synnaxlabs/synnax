// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";

import type { Check } from "@/core/checks";
import type { Condition, Snapshot } from "@/core/snapshot";

interface Step {
  key: installation.UpdateStep;
  label: string;
  /** What the updater does now, inside a sentence. */
  doing: string;
}

const STOP: Step = { key: "stop", label: "Stop the Core", doing: "stopping the Core" };

const RESTORE = "restore";

const listSteps = ({ undo, from, to, step }: installation.Update): Step[] => {
  if (undo) {
    const version = to ?? "the earlier version";
    return [
      STOP,
      {
        key: "install",
        label: `Put ${version} and its settings back`,
        doing: `installing ${version}`,
      },
      { key: "start", label: "Start the Core", doing: "starting the Core" },
    ];
  }
  const steps: Step[] = [
    {
      key: "download",
      label: "Get the new version and check its signature",
      doing: "getting the new version",
    },
    STOP,
    { key: "install", label: "Install the new version", doing: "installing" },
    {
      key: "start",
      label: "Back up and update the settings",
      doing: "updating the settings",
    },
  ];
  if (step === RESTORE)
    steps.push({
      key: RESTORE,
      label: `Put ${from} back`,
      doing: `putting ${from} back`,
    });
  return steps;
};

/** @returns the steps of an update that is on, and how far it is. */
export const listUpdateSteps = (update: installation.Update): Check[] => {
  const steps = listSteps(update);
  const at = steps.findIndex(({ key }) => key === update.step);
  return steps.map(({ key, label }, i) => {
    if (i === at) return { label, outcome: "active" };
    if (i > at) return { label, outcome: "skipped" };
    // The updater puts the old version back when the new one does not work.
    const failed = update.step === RESTORE && key === "start";
    return { label, outcome: failed ? "failed" : "passed" };
  });
};

export interface Progress {
  /** From 0 to 100. */
  value: number;
  /** The step that is on, in one short line. */
  label: string;
}

/** @returns how far an update that is on is. */
export const measureUpdate = (update: installation.Update): Progress => {
  const steps = listSteps(update);
  const at = steps.findIndex(({ key }) => key === update.step);
  return {
    value: ((at + 0.5) / steps.length) * 100,
    label: `Step ${at + 1} of ${steps.length}: ${steps[at]?.doing}`,
  };
};

const UPDATABLE = new Set<Condition>(["running", "stopped", "crashed", "failed"]);

/** @returns whether an update or its undo can start now. */
export const canUpdate = ({ condition, update }: Snapshot): boolean =>
  // The Core still runs while the updater downloads an update that then waits.
  UPDATABLE.has(condition) && update?.phase !== "running";

/** @returns whether an update waits until nothing records. */
export const isUpdateWaiting = ({ update }: Snapshot): boolean =>
  update?.phase === "waiting";

/** @returns one short line that says that the update failed. */
export const describeUpdateFailure = ({ undo, to }: installation.Update): string => {
  if (undo) return to == null ? "Failed to go back" : `Failed to go back to ${to}`;
  return to == null ? "Failed to update the Core" : `Failed to update to ${to}`;
};
