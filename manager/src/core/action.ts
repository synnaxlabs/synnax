// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { installation } from "@synnaxlabs/client/installation/internal";
import * as z from "zod";

import type { Change } from "@/core/change";
import { isMoving } from "@/core/move";
import { canAsk, listInterrupted } from "@/core/question";
import { isSetupLeft, isWaiting, type Snapshot } from "@/core/snapshot";
import { isUpdateWaiting } from "@/core/update";

export const actionKeyZ = z.enum([
  "setup",
  "start",
  "retry",
  "fix",
  "console",
  "copy",
  "update",
  "cancel_update",
  "restart",
  "stop",
  "check",
  "window",
  "hide",
]);
/** What a person can do from the icon of the tool. */
export type ActionKey = z.infer<typeof actionKeyZ>;

export interface Action {
  key: ActionKey;
  label: string;
  /** What the action interrupts, or what it applies to. */
  note?: string;
  disabled?: boolean;
  /** What the action asks of the system. Absent when it only opens or shows something. */
  change?: Change;
}

export interface Actions {
  /** What a person most likely wants now. Empty when the Core needs nothing. */
  main: Action[];
  /** All the others. */
  groups: Action[][];
}

const listMain = (snapshot: Snapshot): Action[] => {
  const disabled = isWaiting(snapshot);
  const start = { disabled, change: { type: "start" } } as const;
  switch (snapshot.condition) {
    case "running":
      return isSetupLeft(snapshot) ? [{ key: "setup", label: "Finish setup" }] : [];
    case "starting":
    case "stopping":
    case "updating":
    case "moving":
      return [];
    case "held":
    case "stopped":
    case "crashed":
      return [{ key: "start", label: "Start Core", ...start }];
    case "failed":
      return [
        { key: "retry", label: "Try again", ...start },
        { key: "fix", label: "See how to fix it" },
      ];
    case "unknown":
      return [{ key: "console", label: "Open Console" }];
  }
};

const listUpdate = (snapshot: Snapshot): Action[] => {
  const { update, latest } = snapshot;
  const disabled = isWaiting(snapshot);
  if (isUpdateWaiting(snapshot))
    return [
      {
        key: "cancel_update",
        label: `Cancel update to ${update?.to}`,
        note: "Waiting",
        disabled,
        change: { type: "cancel_update" },
      },
    ];
  if (!canAsk("update", snapshot)) return [];
  return [{ key: "update", label: `Update to ${latest}`, disabled }];
};

const listRunning = (snapshot: Snapshot): Action[][] => {
  const disabled = isWaiting(snapshot);
  const interrupted = listInterrupted(snapshot);
  return [
    [{ key: "console", label: "Open Console" }, ...listUpdate(snapshot)],
    [
      {
        key: "restart",
        label: "Restart Core",
        disabled: disabled || isMoving(snapshot),
        change: { type: "restart" },
      },
      {
        key: "stop",
        label: "Stop Core",
        // A stop asks nothing, so the person must read this before the click.
        note:
          interrupted.length > 0
            ? `Interrupts ${installation.countRecordings(interrupted)}`
            : undefined,
        disabled,
        change: { type: "stop" },
      },
    ],
  ];
};

/** @returns what a person can do now from the icon of the tool. */
export const listActions = (snapshot: Snapshot): Actions => {
  const groups: Action[][] = [];
  if (snapshot.condition === "running") groups.push(...listRunning(snapshot));
  if (snapshot.condition === "unknown")
    groups.push([{ key: "check", label: "Check again" }]);
  groups.push([
    { key: "window", label: "Open Core Manager" },
    { key: "hide", label: "Remove from system tray" },
  ]);
  return { main: listMain(snapshot), groups };
};
