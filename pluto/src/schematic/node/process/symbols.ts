// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Custom } from "@/schematic/node/common/custom";
import { Part } from "@/schematic/node/common/part";

/** DEFINITIONS holds each process symbol by its name. A part keeps the handle keys it
 * had before it was redrawn, so stored pipes stay on their handles. */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  static_mixer: {
    name: "Static mixer",
    ...Part.define("mixer", [...Part.INLINE, ["3", "top"], ["4", "bottom"]]),
  },
};
