// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import type { Theming } from "@synnaxlabs/lyra/theming";
import type { text as xtext } from "@synnaxlabs/x";

import type { text } from "@/text/aether";

/** @returns how the canvas draws the text of a cell at the level. */
export const canvasLook = (t: Theming.Theme, level: xtext.Level): text.Look => ({
  size: theme.fontSize(t, level),
  weight: 400,
});

/** @returns how the page draws the text of a cell at the level. */
export const pageLook = (t: Theming.Theme, level: xtext.Level): text.Look => {
  const { weight } = t.typography[level];
  return {
    size: theme.fontSize(t, level),
    weight: typeof weight === "number" ? weight : 400,
  };
};
