// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { TimeStamp } from "@synnaxlabs/x";

import { Core } from "@/core";
import type { Native } from "@/native";

// macOS writes the items of a menu in title case.
const LABELS: Partial<Record<Core.ActionKey, string>> = {
  setup: "Finish Setup",
  retry: "Try Again",
  fix: "See How to Fix It",
  check: "Check Again",
  hide: "Remove from Menu Bar",
};

const formatLabel = (
  { key, label }: Core.Action,
  { update }: Core.Snapshot,
): string => {
  if (key === "cancel_update") return `Cancel Update to ${update?.to}`;
  return LABELS[key] ?? label;
};

/** The most recordings that the menu names, so that its actions stay in view. */
const MAX_RECORDINGS = 5;

const SEPARATOR: Native.MenuEntry = { type: "separator" };

const describeState = (core: Core.Snapshot, now: TimeStamp): Native.MenuEntry[] => {
  const { variant, title, reason, detail } = Core.describe(core);
  const { condition, state, request } = core;
  const entries: Native.MenuEntry[] = [
    { type: "state", name: "Synnax Core", title, variant },
  ];
  const note = (text: string, failed = false, end?: string): void => {
    entries.push({ type: "note", text, failed, end });
  };
  if (state != null) {
    const uptime =
      condition === "running"
        ? now.span(state.started).toString("semantic")
        : undefined;
    note(`Version ${state.version}`, false, uptime);
  }
  if (reason.length > 0) note(reason, variant === "error");
  // A menu shows plain text only.
  if (Core.isDiskFull(core)) note(detail.replaceAll("`", ""));
  Core.listProcesses(core).forEach(({ progress, failure }) => {
    if (failure != null) note(failure, true);
    if (progress != null) entries.push({ type: "progress", ...progress });
  });
  if (request?.error != null) note(Core.describeFailure(request.change), true);
  return entries;
};

const listRecordings = (core: Core.Snapshot, now: TimeStamp): Native.MenuEntry[] => {
  const recordings = Core.listInterrupted(core);
  if (recordings.length === 0) return [];
  const entries: Native.MenuEntry[] = [
    SEPARATOR,
    { type: "title", text: Core.isDiskFull(core) ? "Not being saved" : "Recording" },
  ];
  // One line more costs the same height as the line that counts it.
  const count =
    recordings.length > MAX_RECORDINGS ? MAX_RECORDINGS - 1 : recordings.length;
  recordings.slice(0, count).forEach(({ name, started }) => {
    const end = now.span(started).toString("semantic");
    entries.push({ type: "recording", text: name, end });
  });
  const left = recordings.length - count;
  if (left > 0) entries.push({ type: "recording", text: `and ${left} more` });
  return entries;
};

const listGroups = (core: Core.Snapshot): Core.Action[][] => {
  const { main, groups } = Core.listActions(core);
  const address = core.state?.addresses.at(0);
  const all = main.length > 0 ? [main, ...groups] : groups;
  if (core.condition !== "running" || address == null) return all;
  const note = Core.formatAddress(address);
  return all.map((group) =>
    group.flatMap((action) =>
      action.key === "console"
        ? [action, { key: "copy", label: "Copy Address", note }]
        : [action],
    ),
  );
};

/** @returns what the menu of the icon holds on macOS, from top to bottom. */
export const listEntries = (
  core: Core.Snapshot,
  now: TimeStamp,
): Native.MenuEntry[] => [
  ...describeState(core, now),
  ...listRecordings(core, now),
  ...listGroups(core).flatMap((group) => [
    SEPARATOR,
    ...group.map((action): Native.MenuEntry => {
      const { key, note, disabled = false } = action;
      return { type: "action", key, label: formatLabel(action, core), note, disabled };
    }),
  ]),
];
