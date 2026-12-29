// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/core-link/Select.css";

import { link } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Flux, Status } from "@synnaxlabs/pluto";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { useConnectModal } from "@/platform/core-link/Connect";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

const B = "core-link-select";

const BASE_QUERY = { includeStatus: true } as const;

const describe = ({ route }: link.Link): string =>
  route.type === "dial"
    ? Device.formatAddress(route.address.host, route.address.port)
    : "Connects to this Core";

const ListItem = (props: List.ItemRenderProps<link.Key>): ReactElement | null => {
  const item = List.useItem<link.Key, link.Link>(props.itemKey);
  if (item == null) return null;
  return (
    <LSelect.Item {...props} className={CSS.BE(B, "item")} align="center">
      <Flex.Box y grow className={CSS.BE(B, "item-text")}>
        <Text.Text el="span" overflow="fade">
          {item.name}
        </Text.Text>
        <Text.Text el="span" level="small" color={9} overflow="fade">
          {describe(item)}
        </Text.Text>
      </Flex.Box>
      <Status.Indicator status={item.status} tooltipLocation="left" />
    </LSelect.Item>
  );
};

// Matches the height of an item in Select.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE(B, "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = link.linkZ.safeParse(entry);
  return parsed.success ? (
    <Status.ConnectionBadge status={parsed.data.status} />
  ) : undefined;
};

const TRIGGER_PROPS = { renderEndContent: renderStatus };

const CORE_ICON = <Icon.Core />;

interface ConnectButtonProps {
  onConnect: (key: link.Key) => void;
}

const ConnectButton = ({ onConnect }: ConnectButtonProps): ReactElement => {
  const { close } = Dialog.useContext();
  const open = useConnectModal();
  const handleClick = async () => {
    close();
    const key = await open();
    if (key != null) onConnect(key);
  };
  return (
    <Button.CreateListItem size="small" onClick={() => void handleClick()}>
      Connect a Core
    </Button.CreateListItem>
  );
};

/** Props for {@link Select}. */
export interface SelectProps {
  path: deep.Target<link.Key>;
}

/** Selects one of the Cores that this Core has a link to, or connects a new one. */
export const Select = ({ path }: SelectProps): ReactElement => {
  const canConnect = Access.useCreateGranted(link.TYPE_RESOURCE_ID);
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    link.RetrieveRequest,
    link.Link,
    link.RetrieveSingleParams
  >((client) => client.links, {
    name: "Cores",
    query: BASE_QUERY,
    itemQuery: (key: link.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Form.Field<link.Key> path={path} label="Core" grow>
      {({ value, onChange, preview }) => (
        <LSelect.Single<link.Key, link.Link | undefined>
          resourceName="Core"
          value={value}
          onChange={onChange}
          preview={preview}
          allowNone={false}
          data={data}
          getItem={getItem}
          subscribe={subscribe}
          onFetchMore={more}
          onSearch={search}
          status={status}
          itemHeight={ITEM_HEIGHT}
          emptyContent="No Cores connected"
          footer={canConnect && <ConnectButton onConnect={onChange} />}
          icon={CORE_ICON}
          grow
          dialogProps={DIALOG_PROPS}
          triggerProps={TRIGGER_PROPS}
        >
          {({ key, ...p }) => <ListItem key={key} {...p} />}
        </LSelect.Single>
      )}
    </Form.Field>
  );
};
