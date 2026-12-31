// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Cell } from "@/table/cells";
import { useTextWidth } from "@/table/fit";

// The widest that a column gets for a name, in px. A longer name wraps.
const MAX_WIDTH = 280;

/** @returns a function that gives the width in px that a column gets for a name. */
export const useNameWidth = (): ((config: Cell.ConfigOf<"text">) => number) => {
  const textWidth = useTextWidth();
  return (config) => Math.min(MAX_WIDTH, textWidth(config));
};
