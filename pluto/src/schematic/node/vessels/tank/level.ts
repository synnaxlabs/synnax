// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";

import { Flow } from "@/schematic/flow";

/**
 * @returns the color of a level that has none of its own: the medium in the color that
 * the wall draws in, mixed over the ground so the canvas paints it opaque.
 * @param stroke - The color a person picked for the wall.
 */
export const autoLevelColor = (t: theme.Theme, stroke?: color.Color): color.Color =>
  color.over(theme.symbolColor(t, stroke), t.colors.gray.l0, Flow.TINT.level);
