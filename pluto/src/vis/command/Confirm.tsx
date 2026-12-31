// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

export interface ConfirmProps extends Required<
  Pick<Dialog.FrameProps, "visible" | "onVisibleChange" | "anchor">
> {
  /** name is the name of the control that the person pressed. */
  name: string;
  /** onConfirm sends the command. A cancel, Escape, or a press outside sends nothing. */
  onConfirm: Button.ButtonProps["onClick"];
}

/** Confirm asks, beside the control that a person pressed, before a command goes out. */
export const Confirm = ({
  name,
  visible,
  onVisibleChange,
  anchor,
  onConfirm,
}: ConfirmProps): ReactElement => {
  const message = name === "" ? "Send the command?" : `Send "${name}"?`;
  return (
    <Dialog.Frame visible={visible} onVisibleChange={onVisibleChange} anchor={anchor}>
      {/* The dialog takes the focus, not a button in it, so a held Enter sends nothing. */}
      <Menu.Dialog itemless aria-label={message}>
        <Flex.Box y gap="medium">
          <Text.Text weight={450}>{message}</Text.Text>
          <Flex.Box x gap="small" justify="end">
            <Button.Button variant="outlined" onClick={() => onVisibleChange(false)}>
              Cancel
            </Button.Button>
            <Button.Button
              variant="filled"
              onClick={(e) => {
                onVisibleChange(false);
                onConfirm?.(e);
              }}
            >
              Send
            </Button.Button>
          </Flex.Box>
        </Flex.Box>
      </Menu.Dialog>
    </Dialog.Frame>
  );
};
