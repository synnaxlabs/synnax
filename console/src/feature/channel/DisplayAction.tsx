// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/channel/DisplayAction.css";

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import type { ReactElement, ReactNode } from "react";
import { useDispatch } from "react-redux";

import { CSS } from "@/platform/css";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

const B = "channel-display";

interface ItemProps {
  fact: Session.Channel.Fact;
  children: ReactNode;
}

const Item = ({ fact, children }: ItemProps): ReactElement => {
  const hidden = Session.Channel.useSelectHiddenFacts();
  const dispatch = useDispatch();
  const shown = !hidden.includes(fact);
  const Eye = shown ? Icon.Visible : Icon.Hidden;
  const handleClick = () =>
    dispatch(
      Session.Channel.setHiddenFacts(
        shown ? [...hidden, fact] : hidden.filter((other) => other !== fact),
      ),
    );
  return (
    <Menu.Item
      itemKey={fact}
      role="menuitemcheckbox"
      aria-checked={shown}
      textColor={shown ? undefined : 8}
      className={CSS.BE(B, "item")}
      onClick={handleClick}
    >
      {children}
      <Eye className={CSS.BE(B, "eye")} />
    </Menu.Item>
  );
};

// The frame gives the focus back to the eye when Escape closes the menu.
const Trigger = (): ReactElement => {
  const { toggle, triggerRef } = Dialog.useContext();
  return (
    <Toolbar.Action ref={triggerRef} tooltip="Show and hide" onClick={toggle}>
      <Icon.Visible />
    </Toolbar.Action>
  );
};

/** Opens the menu that shows and hides the facts at the end of each channel. */
export const DisplayAction = (): ReactElement => (
  <Dialog.Frame>
    <Trigger />
    <Menu.Dialog aria-label="Show and hide">
      <Menu.Menu>
        <Item fact="device">
          <Icon.Device />
          Device
        </Item>
        <Item fact="port">
          <Icon.Port />
          Port
        </Item>
        <Menu.Divider />
        <Item fact="value">
          <Icon.Value />
          Value
        </Item>
      </Menu.Menu>
    </Menu.Dialog>
  </Dialog.Frame>
);
