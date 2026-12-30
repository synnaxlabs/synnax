// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/StaleBadge.css";

import type { location } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Staleness } from "@/vis/staleness";

export interface StaleBadgeProps {
  /** The top corner of the cell that holds the clock. */
  side?: location.X;
}

/**
 * Shows in a top corner of a cell that its reading is stale. It goes directly in the
 * content of the cell, so it takes the rounded corner of the cell.
 */
export const StaleBadge = ({ side = "left" }: StaleBadgeProps): ReactElement => (
  <div className={CSS.cls(CSS.BE("table", "stale"), CSS.loc(side))}>
    <Staleness.Badge />
  </div>
);
