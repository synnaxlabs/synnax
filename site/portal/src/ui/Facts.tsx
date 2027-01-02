// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import type { PropsWithChildren, ReactElement } from "react";

import { Panel } from "@/ui/Panel";

/** Facts is a panel of labeled values laid out on a grid. */
export const Facts = ({ children }: PropsWithChildren): ReactElement => (
  <Panel className="portal-facts">{children}</Panel>
);

export interface FactProps {
  label: string;
  value: string;
  /** long gives a key or an email two columns, and wraps it instead of cutting it. */
  long?: boolean;
  /** copyLabel names a button that copies the value. No button shows without it. */
  copyLabel?: string;
}

/** Fact is one labeled value in {@link Facts}. */
export const Fact = ({
  label,
  value,
  long = false,
  copyLabel,
}: FactProps): ReactElement => {
  const text = (
    <Text.Text
      level="h5"
      el="p"
      weight={500}
      color={11}
      overflow="fade"
      className="portal-fact__value"
    >
      {value}
    </Text.Text>
  );
  return (
    <Flex.Box
      y
      gap="tiny"
      className={long ? "portal-fact portal-fact--long" : "portal-fact"}
    >
      <Text.Text level="small" color={9}>
        {label}
      </Text.Text>
      {copyLabel == null ? (
        text
      ) : (
        <Flex.Box x align="center" gap="small">
          {text}
          <Button.Copy
            variant="text"
            size="small"
            text={value}
            aria-label={copyLabel}
            className="portal-fact__copy"
          />
        </Flex.Box>
      )}
    </Flex.Box>
  );
};
