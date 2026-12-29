// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { aether } from "@/aether/aether";

/** @returns c and every component under it, each parent before its children. */
export const flatten = (c: aether.Component): aether.Component[] => [
  c,
  ...(c instanceof aether.Composite ? c.children.flatMap(flatten) : []),
];

/** @returns the first component of type in the tree of root, or null if none is. */
export const find = <C extends aether.Component>(
  root: aether.Component,
  type: abstract new (...args: never[]) => C,
): C | null => flatten(root).find((c): c is C => c instanceof type) ?? null;
