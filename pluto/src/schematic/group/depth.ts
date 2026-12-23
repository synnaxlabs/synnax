// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// depthOf returns how many groups hold the key.
export const depthOf = (key: string, parentOf: ReadonlyMap<string, string>): number => {
  let depth = 0;
  for (let p = parentOf.get(key); p != null; p = parentOf.get(p)) depth++;
  return depth;
};
