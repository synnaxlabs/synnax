// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { equal } from "@/deep/equal";
import { narrow } from "@/narrow";

type PathValueTuple = [any, any];

/**
 * @returns every path where the two objects disagree, mapped to their two values. Use
 * it to report what a change actually touched.
 */
export const difference = (
  obj1: Record<string, any>,
  obj2: Record<string, any>,
  path: string = "",
): Record<string, PathValueTuple> => {
  const diffMap: Record<string, PathValueTuple> = {};

  const compare = (a: unknown, b: unknown, currentPath: string): void => {
    if (a === b) return;
    if (Array.isArray(a) && Array.isArray(b) && a.length === b.length) {
      for (let i = 0; i < a.length; i++) compare(a[i], b[i], `${currentPath}[${i}]`);
      return;
    }
    if (narrow.isPlainObject(a) && narrow.isPlainObject(b)) {
      const keys = new Set([...Object.keys(a), ...Object.keys(b)]);
      keys.forEach((key) =>
        compare(a[key], b[key], currentPath !== "" ? `${currentPath}.${key}` : key),
      );
      return;
    }
    if (!equal(a, b)) diffMap[currentPath] = [a, b];
  };

  compare(obj1, obj2, path);
  return diffMap;
};
