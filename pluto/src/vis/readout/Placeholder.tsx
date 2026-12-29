// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { color, text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

/** PLACEHOLDER shows in a readout while it has no data. */
export const PLACEHOLDER = "--";

export interface PlaceholderProps {
  level: text.Level;
  /** The color behind the text. Absent, it shows on the theme's background. */
  fill?: color.Crude;
}

/** Placeholder is the {@link PLACEHOLDER} of a readout that shows on the page. */
export const Placeholder = ({ level, fill }: PlaceholderProps): ReactElement => (
  <Text.Text
    level={level}
    variant="numeric"
    color={theme.mutedTextOn(Theming.use(), fill)}
  >
    {PLACEHOLDER}
  </Text.Text>
);
