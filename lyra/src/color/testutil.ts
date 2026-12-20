// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Palette } from "@/color/named";

/** PALETTES holds two palettes for specs of a color library. */
export const PALETTES: Palette[] = [
  {
    key: "series",
    name: "Series",
    colors: [
      { key: "ocean", name: "Ocean", light: "#3e8bff", dark: "#1a4f99" },
      { key: "moss", name: "Moss", light: "#4caf50" },
    ],
  },
  {
    key: "status",
    name: "Status",
    colors: [{ key: "alarm", name: "Alarm", light: "#ff0000" }],
  },
];
