// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/toolbar/Change.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Text } from "@synnaxlabs/lyra/text";
import { strings } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/platform/css";

export interface ChangeProps extends PropsWithChildren {
  /** The word for what changes, such as "symbol". */
  noun: string;
  /** What the selection is now. */
  name: string;
  /** Whether a click in the {@link Palette} changes the selection. */
  changing: boolean;
  onChangingChange: (changing: boolean) => void;
}

/**
 * What the selection is, with a button that changes it to another item of a
 * {@link Palette}. The children go after the button.
 */
export const Change = ({
  noun,
  name,
  changing,
  onChangingChange,
  children,
}: ChangeProps): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("toolbar", "change")}>
    {changing ? (
      <>
        <Flex.Box
          x
          align="center"
          gap="small"
          className={CSS.BE("toolbar", "change-chip")}
        >
          <Text.Text level="small" weight={500} color={11}>
            Changing {name}
          </Text.Text>
          <Text.Text level="small" color={9}>
            Click a {noun} to change to it
          </Text.Text>
        </Flex.Box>
        <Button.Button
          variant="outlined"
          size="small"
          aria-label={`Cancel ${noun} change`}
          onClick={() => onChangingChange(false)}
        >
          Cancel
        </Button.Button>
      </>
    ) : (
      <>
        <Text.Text level="small" color={9}>
          {strings.capitalize(noun)}
        </Text.Text>
        <Text.Text
          level="p"
          weight={500}
          color={10}
          className={CSS.BE("toolbar", "change-name")}
        >
          {name}
        </Text.Text>
        <Button.Button
          variant="text"
          size="small"
          textColor="var(--pluto-primary-p1)"
          aria-label={`Change ${noun}`}
          tooltip={`Change to another ${noun}`}
          onClick={() => onChangingChange(true)}
        >
          Change
        </Button.Button>
        {children}
      </>
    )}
  </Flex.Box>
);
