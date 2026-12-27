// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ElementConfig } from "@/schematic/element";
import { Group } from "@/schematic/group";
import type { Target } from "@/schematic/menu/context";
import { Node } from "@/schematic/node";

export interface TargetParams {
  selected: readonly string[];
  /** readConfig returns the config of a node or a line. */
  readConfig: (key: string) => ElementConfig | undefined;
  parentOf: Map<string, string>;
  lines: readonly Group.Line[];
}

/**
 * @returns what a menu on the selection acts on. A member counts only when its group
 * is not in the selection, and a line only when no selected group holds it, since each
 * goes with the group.
 */
export const targetOf = ({
  selected,
  readConfig,
  parentOf,
  lines,
}: TargetParams): Target => {
  const configs = Group.unitsOf(selected, parentOf, lines).flatMap(
    (k) => readConfig(k) ?? [],
  );
  const nodes = configs.filter(Node.isConfig);
  const lineCount = configs.length - nodes.length;
  if (nodes.length === 0) {
    if (lineCount === 0) return "canvas";
    return lineCount === 1 ? "line" : "lines";
  }
  if (nodes.length > 1 || lineCount > 0) return "symbols";
  return Node.GroupBox.isConfig(nodes[0]) ? "group" : "symbol";
};
