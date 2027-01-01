// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { type ReactElement, useState } from "react";
import { useDispatch } from "react-redux";

import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

const NAMES: Record<Session.Channel.Fact, string> = {
  device: "Device",
  port: "Port",
  value: "Value",
};

interface ItemProps extends List.ItemProps<Session.Channel.Fact> {}

const Item = (props: ItemProps): ReactElement => {
  const { itemKey } = props;
  const hidden = Session.Channel.useSelectHiddenFacts().includes(itemKey);
  const name = NAMES[itemKey];
  return (
    <Select.Item<Session.Channel.Fact>
      {...props}
      textValue={name}
      align="center"
      justify="between"
    >
      {name}
      {hidden ? <Icon.Hidden /> : <Icon.Visible />}
    </Select.Item>
  );
};

/** Opens the menu that shows and hides the facts at the end of each channel. */
export const DisplayAction = (): ReactElement => {
  const [visible, setVisible] = useState(false);
  const hidden = Session.Channel.useSelectHiddenFacts();
  const dispatch = useDispatch();
  const facts = Session.Channel.FACTS;
  const handleChange = (shown: Session.Channel.Fact[]) =>
    dispatch(
      Session.Channel.setHiddenFacts(facts.filter((fact) => !shown.includes(fact))),
    );
  return (
    <Dialog.Frame visible={visible} onVisibleChange={setVisible}>
      <Toolbar.Action tooltip="Show and hide" onClick={() => setVisible(!visible)}>
        <Icon.Visible />
      </Toolbar.Action>
      <Dialog.Dialog background={1} rounded="medium">
        <Select.Frame<Session.Channel.Fact>
          multiple
          allowNone
          closeDialogOnSelect={false}
          data={facts}
          value={facts.filter((fact) => !hidden.includes(fact))}
          onChange={handleChange}
        >
          <List.Scroll aria-label="Show and hide">
            <List.Items<Session.Channel.Fact>>
              {({ key, ...p }) => <Item key={key} {...p} />}
            </List.Items>
          </List.Scroll>
        </Select.Frame>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
