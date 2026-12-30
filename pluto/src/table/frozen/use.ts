// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { construct, type ConstructArgs, type Frozen } from "@/table/frozen/frozen";

/** @returns the rows and columns that stay in view, the same object while they do. */
export const use = (args: ConstructArgs): Frozen => {
  const { count, size } = construct(args);
  // The compiler caches an object on the values in it, so a new view or a new size of
  // another row makes no new object.
  return { count: { x: count.x, y: count.y }, size: { x: size.x, y: size.y } };
};
