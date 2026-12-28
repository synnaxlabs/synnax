// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { payload } from "@synnaxlabs/x";

const NUMBERS: ReadonlySet<payload.Kind> = new Set(["float", "integer", "unsigned"]);

/** @returns whether a channel of the data type can hold scaled values. */
export const holdsScaled = (dataType: string): boolean => {
  const kind = payload.kindOf(dataType);
  return kind != null && NUMBERS.has(kind);
};
