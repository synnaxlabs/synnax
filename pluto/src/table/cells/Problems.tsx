// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { StaleBadge, type StaleBadgeProps } from "@/table/cells/StaleBadge";
import { Problem } from "@/vis/problem";

const NONE: channel.Key[] = [];
const NO_CELLS: string[] = [];

export interface CellProblems {
  /** The channel that the cell reads, or 0 for none. */
  channel?: channel.Key;
  stale?: boolean;
  /** Whether a sample has arrived. */
  received?: boolean;
  /** Whether the value names nothing that the cell can show. */
  unmatched?: boolean;
  /** Whether the client could not load the channel. */
  unreadable?: boolean;
  /** Whether the Core deleted a channel of the cell. */
  deleted?: boolean;
}

/** Tells the table what is wrong with the cells, which all have the same problems. */
export const useProblems = (
  cells: readonly string[],
  {
    channel = 0,
    stale = false,
    received = true,
    unmatched = false,
    unreadable = false,
    deleted = false,
  }: CellProblems,
): void => {
  // A deleted channel explains the rest, so the cell never gives two causes for it.
  const read =
    cells.length === 0 || deleted || primitive.isZero(channel) ? NONE : [channel];
  const missing = Problem.useMissing(received || unreadable ? NONE : read);
  Problem.useSharedReport(cells, {
    name: "",
    stale: stale ? read : NONE,
    missing,
    unmatched: unmatched ? read : NONE,
    unreadable: unreadable ? read : NONE,
    deleted,
  });
};

export interface ProblemsProps extends StaleBadgeProps, CellProblems {
  cellKey: string;
  /** Whether the table reports the problems of the cell, so the cell must not. */
  watched?: boolean;
}

/**
 * Tells the table what is wrong with a cell, and shows a clock in its corner while its
 * reading is stale. Render one in a cell at a time, directly in its content.
 */
export const Problems = ({
  cellKey,
  watched = false,
  side,
  ...problems
}: ProblemsProps): ReactElement | null => {
  useProblems(watched ? NO_CELLS : [cellKey], problems);
  const { stale = false, deleted = false } = problems;
  return stale && !deleted ? <StaleBadge side={side} /> : null;
};
