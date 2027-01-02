// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/udp/socket/Select.css";

import { udp } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select as LSelect } from "@synnaxlabs/lyra/select";
import { Flux, Location, Project } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useConnectModal } from "@/feature/udp/socket/Connect";
import { NETWORK } from "@/feature/udp/socket/network";
import { useMultiple } from "@/feature/udp/socket/queries";
import { CSS } from "@/platform/css";
import { Device } from "@/platform/device";

/** Where the socket sends datagrams, or where it binds when it only receives. */
const formatLocation = ({ local, remote }: udp.socket.Socket): string =>
  remote == null
    ? Device.formatAddress(local.host ?? "", local.port ?? 0)
    : Device.formatAddress(remote.host, remote.port);

const ListItem = (props: List.ItemRenderProps<udp.socket.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<udp.socket.Key, udp.socket.Socket>(itemKey);
  if (item == null) return null;
  return (
    <LSelect.Item
      {...props}
      className={CSS.BE("udp-socket-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("udp-socket-select", "item-text")}>
        <LSelect.ItemName
          itemKey={itemKey}
          className={CSS.BE("udp-socket-select", "item-name")}
        >
          {item.name}
        </LSelect.ItemName>
        <Location.Location
          value={formatLocation(item)}
          format={NETWORK.location}
          className={CSS.BE("udp-socket-select", "item-location")}
        />
      </Flex.Box>
      <Project.GlobalMark record={item} />
    </LSelect.Item>
  );
};

// Matches the item height in Select.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("udp-socket-select", "dialog") };

const SelectList = ({
  value,
  onChange,
  resourceName = "device",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const filter = Project.useDocumentFilter();
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    udp.socket.RetrieveRequest,
    udp.socket.Socket,
    udp.socket.RetrieveSingleParams
  >((client) => client.udp.sockets, {
    name: "UDP sockets",
    filter,
    itemQuery: (key: udp.socket.Key) => ({ key }),
  });
  return (
    <LSelect.Single<udp.socket.Key, udp.socket.Socket | undefined>
      {...rest}
      resourceName={resourceName}
      value={value}
      onChange={onChange}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
      onSearch={search}
      status={status}
      itemHeight={ITEM_HEIGHT}
      dialogProps={DIALOG_PROPS}
    >
      {({ key, ...p }) => <ListItem key={key} {...p} />}
    </LSelect.Single>
  );
};

// A socket holds its whole address, so it is always configured.
const retrieve: Device.SelectSource["retrieve"] = async (client, key) => {
  const { rack } = await client.udp.sockets.retrieve({ key });
  return { rack, configured: true };
};

const SOURCE: Device.SelectSource = {
  List: SelectList,
  resourceID: udp.socket.resourceID,
  retrieve,
};

const EMPTY_CONTENT = "No UDP devices connected";

/** Selects the UDP socket of a task form, and offers one to a form with none. */
export const { Select, useNoneSelected } = Device.createSelect({
  source: SOURCE,
  integration: NETWORK,
  emptyContent: EMPTY_CONTENT,
  resource: udp.socket.TYPE_RESOURCE_ID,
  useConnectModal,
  useMultiple,
});
