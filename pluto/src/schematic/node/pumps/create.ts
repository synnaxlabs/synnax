// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { Custom } from "@/schematic/node/common/custom";

/**
 * @returns the spec of a pump with a handle at the middle of each side, inset from the
 * edge of the drawing by the given fraction of its size. The shapes, when given, add
 * parts and replace the looks of the pump family.
 */
export const create = (
  svg: string,
  inset: number,
  shapes?: Pick<schematic.symbol.Spec, "parts" | "looks">,
): schematic.symbol.Spec =>
  Custom.createBuiltin({
    family: "pump",
    svg,
    handles: [
      { key: "1", position: { x: inset, y: 0.5 }, orientation: "left" },
      { key: "2", position: { x: 1 - inset, y: 0.5 }, orientation: "right" },
      { key: "3", position: { x: 0.5, y: inset }, orientation: "top" },
      { key: "4", position: { x: 0.5, y: 1 - inset }, orientation: "bottom" },
    ],
    ...shapes,
  });
