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
import { type ReactElement, useEffect, useLayoutEffect, useRef } from "react";

interface ContentProps {
  /** name is the name of the control that the person pressed. */
  name: string;
  /** anchor is that control. The dialog opens beside it and gives the focus back. */
  anchor: HTMLElement | null;
  /** onConfirm sends the command. A cancel, Escape, or a press outside does not. */
  onConfirm: Button.ButtonProps["onClick"];
}

export interface ConfirmProps
  extends
    ContentProps,
    Required<Pick<Dialog.FrameProps, "visible" | "onVisibleChange">> {}

// Content mounts for each open.
const Content = ({ name, anchor, onConfirm }: ContentProps): ReactElement => {
  const { close, triggerRef } = Dialog.useContext();
  const ref = useRef<HTMLDivElement>(null);
  const surface = Menu.useSurface(ref);
  useLayoutEffect(() => {
    triggerRef(anchor);
  });
  // The dialog takes the focus, not a button, so a held Enter sends nothing.
  useEffect(() => ref.current?.focus({ preventScroll: true }), []);
  const message = name === "" ? "Send the command?" : `Send "${name}"?`;
  return (
    <Dialog.Dialog {...surface} aria-label={message}>
      <Flex.Box y gap="medium">
        <Text.Text weight={450}>{message}</Text.Text>
        <Flex.Box x gap="small" justify="end">
          <Button.Button variant="outlined" onClick={close}>
            Cancel
          </Button.Button>
          <Button.Button
            variant="filled"
            onClick={(e) => {
              close();
              onConfirm?.(e);
            }}
          >
            Send
          </Button.Button>
        </Flex.Box>
      </Flex.Box>
    </Dialog.Dialog>
  );
};

/** Confirm asks, beside the control that a person pressed, before a command is sent. */
export const Confirm = ({
  visible,
  onVisibleChange,
  ...rest
}: ConfirmProps): ReactElement => (
  <Dialog.Frame
    visible={visible}
    onVisibleChange={onVisibleChange}
    anchor={rest.anchor}
  >
    {visible && <Content {...rest} />}
  </Dialog.Frame>
);
