// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Lines } from "@/task/where.gen";

/**
 * The typed lines of a task Where. Only the Core can check which Arc a task runs and
 * which ICDs it uses.
 */
export const LINES: Lines = {
  hasRack: (task, hasRack) => (task.rack != null) === hasRack,
  arcs: null,
  icds: null,
};
