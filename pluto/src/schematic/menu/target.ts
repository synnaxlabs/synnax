// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ElementConfig } from "@/schematic/element";
import type { Target } from "@/schematic/menu/context";
import { Node } from "@/schematic/node";

export interface TargetParams {
  selected: readonly string[];
  configs: Record<string, ElementConfig>;
  parentOf: Map<string, string>;
}

/**
 * @returns what a menu on the selection acts on. A member counts only when its group
 * is not in the selection, since it moves with the group.
 */
export const targetOf = ({ selected, configs, parentOf }: TargetParams): Target => {
  if (selected.length === 0) return "canvas";
  const set = new Set(selected);
  const units: string[] = [];
  let lines = 0;
  for (const key of selected) {
    const config = configs[key];
    if (config == null) continue;
    if (!Node.isConfig(config)) lines++;
    else {
      const parent = parentOf.get(key);
      if (parent == null || !set.has(parent)) units.push(key);
    }
  }
  if (units.length === 0) {
    if (lines === 0) return "canvas";
    return lines === 1 ? "line" : "lines";
  }
  if (units.length > 1 || lines > 0) return "symbols";
  return configs[units[0]].variant === Node.GroupBox.VARIANT ? "group" : "symbol";
};
