// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/unit/Items.css";

import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { options } from "@/unit/options";

/** Props for {@link Items}. */
export interface ItemsProps extends Pick<Select.ItemProps<string>, "propagateClick"> {
  /** The units of the numbers. The options are those that one of them converts to. */
  sources: readonly string[];
}

/** The options of a list of units, found by symbol, name, or alias. */
export const Items = ({ sources, ...rest }: ItemsProps): ReactElement[] =>
  options(sources).map(({ symbol, name, aliases }) => (
    <Select.Item
      key={symbol}
      itemKey={symbol}
      textValue={[symbol, name, ...aliases].join(" ")}
      label={symbol}
      {...rest}
    >
      {symbol}
      <Text.Text color={9} overflow="fade" className={CSS.BE("unit-items", "name")}>
        {name}
      </Text.Text>
    </Select.Item>
  ));
