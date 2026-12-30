// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/shortcut/Keys.css";

import type { text } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Text } from "@/text";

/** Props for {@link Keys}. */
export interface KeysProps {
  /** The keys in the order they print: letters, words, or icons. */
  symbols: (ReactElement | string)[];
  level?: text.Level;
}

const isWord = (symbol: ReactElement | string): boolean =>
  typeof symbol === "string" && symbol.length > 1;

/** Renders the keys of one chord as one chip, sized to the running text. */
export const Keys = ({ symbols, level }: KeysProps): ReactElement => (
  <Text.Text
    level={level}
    className={CSS.cls(
      CSS.BE("shortcut", "keys"),
      symbols.slice(0, -1).some(isWord) && CSS.BEM("shortcut", "keys", "spelled"),
    )}
    el="span"
    gap="tiny"
  >
    {symbols.map((symbol, i) => (
      <Text.Text key={i} el="span" variant="keyboard" level={level}>
        {symbol}
      </Text.Text>
    ))}
  </Text.Text>
);
