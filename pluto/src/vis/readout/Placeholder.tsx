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
import type { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { Text as PText } from "@/text";
import type { text } from "@/text/aether";

/** PLACEHOLDER shows in a readout while it has no data. */
export const PLACEHOLDER = "--";

export interface PlaceholderProps {
  /** How the readout draws. The placeholder takes a muted color in place of its own. */
  look: text.Look;
  /** The color behind the text. Absent, it shows on the theme's background. */
  fill?: color.Crude;
}

/** Placeholder is the {@link PLACEHOLDER} of a readout that shows on the page. */
export const Placeholder = ({ look, fill }: PlaceholderProps): ReactElement => (
  <Text.Text
    {...PText.usePageProps(look)}
    variant="numeric"
    color={theme.mutedTextOn(Theming.use(), fill)}
  >
    {PLACEHOLDER}
  </Text.Text>
);
