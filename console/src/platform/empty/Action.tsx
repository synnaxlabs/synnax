// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";

export interface ActionProps
  extends
    Omit<Flex.BoxProps<"div">, "onClick">,
    Pick<Text.TextProps<"button">, "onClick" | "level"> {
  message: string;
  /** Labels a button, shown as a link, that runs onClick. */
  action?: string;
  /** The command that runs the same action. Its keys show beside the link. */
  command?: string;
}

export const Action = ({
  message,
  action,
  command,
  onClick,
  direction,
  level,
  x,
  y = true,
  ...rest
}: ActionProps) => (
  <Flex.Box center {...rest}>
    <Text.Text
      y={y}
      x={x}
      center
      status="disabled"
      direction={direction}
      gap="tiny"
      level={level}
    >
      {message}
      {action && (
        <Text.Text<"button">
          el="button"
          type="button"
          variant="link"
          level={level}
          onClick={onClick}
        >
          {action}
        </Text.Text>
      )}
      {action && command && <Shortcut.Text command={command} level="small" />}
    </Text.Text>
  </Flex.Box>
);
