// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";

interface FactProps extends PropsWithChildren {
  name: string;
  value: string;
  /** Numeric for a value that changes in place. */
  variant?: Text.Variant;
}

/** A name and its value on one line, with the actions on it as children. */
export const Fact = ({ name, value, variant, children }: FactProps): ReactElement => (
  <Flex.Box x align="center" justify="between" gap="large">
    <Text.Text color={9}>{name}</Text.Text>
    <Flex.Box x align="center" gap="small" className={CSS.BE("cluster-panel", "value")}>
      <Text.Text variant={variant} overflow="fade">
        {value}
      </Text.Text>
      {children}
    </Flex.Box>
  </Flex.Box>
);
