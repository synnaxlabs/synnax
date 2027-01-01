// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/Problems.css";

import type { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Legend } from "@/vis/legend";
import { Problem } from "@/vis/problem";

const ENTRY_SELECTOR = `.${Legend.ENTRY_CLASS}`;

const PREFER: Tooltip.FrameProps["prefer"] = [
  { targetCorner: location.CENTER_RIGHT, dialogCorner: location.CENTER_LEFT },
  { targetCorner: location.CENTER_LEFT, dialogCorner: location.CENTER_RIGHT },
  { targetCorner: location.BOTTOM_LEFT, dialogCorner: location.TOP_LEFT },
];

export interface EntryProblemProps {
  /** The key of the legend entry. */
  entryKey: string;
}

/** Shows in a legend entry that its line lost data. */
export const EntryProblem = ({ entryKey }: EntryProblemProps): ReactElement | null => {
  const reported = Problem.useReported(entryKey);
  if (reported == null) return null;
  // The label of a line already says that its channel is deleted.
  const report = { ...reported, deleted: [] };
  if (!Problem.isShown(report)) return null;
  return (
    <div className={CSS.B("legend-problem")}>
      <Problem.Badges {...Problem.badgesOf(report)} />
    </div>
  );
};

export interface EntryReasonProps {
  legend: HTMLElement;
}

/** Tells why the line of the legend entry under the pointer lost data. */
export const EntryReason = ({ legend }: EntryReasonProps): ReactElement => (
  <Problem.HoverReason
    root={legend}
    selector={ENTRY_SELECTOR}
    keyOf={Legend.entryKeyOf}
    prefer={PREFER}
  />
);
