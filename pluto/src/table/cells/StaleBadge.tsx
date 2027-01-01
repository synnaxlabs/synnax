// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/StaleBadge.css";

import type { location } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";
import { Problem } from "@/vis/problem";
import { Staleness } from "@/vis/staleness";

export interface StaleBadgeProps {
  /** The top corner of the cell that holds the clock. */
  side?: location.X;
}

const Corner = ({
  side = "left",
  children,
}: PropsWithChildren<StaleBadgeProps>): ReactElement => (
  <div className={CSS.cls(CSS.BE("table", "stale"), CSS.loc(side))}>{children}</div>
);

/**
 * Shows in a top corner of a cell that its reading is stale. It goes directly in the
 * content of the cell, so it takes the rounded corner of the cell.
 */
export const StaleBadge = (props: StaleBadgeProps): ReactElement => (
  <Corner {...props}>
    <Staleness.Badge />
  </Corner>
);

/**
 * Shows in the same corner that the Core deleted the state channel of a control that
 * still works.
 */
export const DeletedBadge = (): ReactElement => (
  <Corner>
    <Problem.DeletedBadge />
  </Corner>
);

/**
 * Shows beside them that the device did not respond to what a person sent from the
 * cell.
 */
export const UnappliedBadge = (): ReactElement => (
  <Corner>
    <Problem.UnappliedBadge />
  </Corner>
);
