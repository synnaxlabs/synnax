// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import type { Names } from "@/schematic/node/builtins";
import { Part } from "@/schematic/node/common/part";

/** LINE maps each line part to the kind it draws and its handles. A part keeps the
 * handle keys it had before it was redrawn, so stored pipes stay on their handles. */
const LINE = {
  static_mixer: ["mixer", [...Part.INLINE, ["3", "top"], ["4", "bottom"]]],
} as const satisfies Part.Line;

/** PARTS maps the name of each line part to the function that draws it for a pipe of a
 * given outer width. */
export const PARTS = Part.sized(LINE);

/** BUILTINS maps the name of each built-in process symbol to its spec. */
export const BUILTINS: Record<keyof typeof LINE, schematic.symbol.Spec> =
  Part.specs(LINE);

/** NAMES maps the name of each built-in process symbol to its names. */
export const NAMES = {
  static_mixer: { name: "Static mixer", label: "Static mixer" },
} as const satisfies Record<keyof typeof BUILTINS, Names>;
