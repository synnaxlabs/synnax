// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/** WALL is the thickness of a pipe, jacket or vessel wall in diagram units. */
export const WALL = 1.5;

/** Tube is the tube of a pipe, as the symbol it meets sees it. */
export interface Tube {
  /** width is the outer width of the tube. */
  width: number;
  /** inner is the outer width of the tube inside a jacket, absent with no jacket. */
  inner?: number;
}
