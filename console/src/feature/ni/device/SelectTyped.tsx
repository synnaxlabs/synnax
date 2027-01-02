// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/ni/device/SelectTyped.css";

import { ni, type rack } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Project, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { CSS } from "@/platform/css";
import type { Device } from "@/platform/device";

const ListItem = (props: List.ItemRenderProps<ni.device.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<ni.device.Key, ni.device.Device>(itemKey);
  if (item == null) return null;
  const { name, model, status } = item;
  return (
    <Select.Item
      {...props}
      className={CSS.BE("ni-device-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("ni-device-select", "item-text")}>
        <Select.ItemName itemKey={itemKey}>{name}</Select.ItemName>
        <Text.Text el="span" level="small" color={9} overflow="fade">
          {model}
        </Text.Text>
      </Flex.Box>
      <Project.GlobalMark record={item} />
      <Status.Indicator status={status} tooltipLocation="left" />
    </Select.Item>
  );
};

// Matches the item height in SelectTyped.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("ni-device-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = ni.device.deviceZ.safeParse(entry);
  return parsed.success ? (
    <Status.ConnectionBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

export interface SelectSingleProps extends Device.SelectListProps {
  /** Lists only the devices on the rack. */
  rack?: rack.Key;
  /** Hides the devices it rejects. */
  filter?: (device: ni.device.Device) => boolean;
  className?: string;
}

/** Selects one NI device from the typed device table. */
export const SelectSingle = ({
  value,
  onChange,
  triggerProps,
  resourceName = "NI device",
  rack,
  filter,
  ...rest
}: SelectSingleProps): ReactElement => {
  const usable = Project.useDocumentFilter(filter);
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    ni.device.RetrieveRequest,
    ni.device.Device,
    ni.device.RetrieveSingleParams
  >((client) => client.ni.devices, {
    name: "NI devices",
    query: rack == null ? BASE_QUERY : { ...BASE_QUERY, where: { rack: { eq: rack } } },
    filter: usable,
    itemQuery: (key: ni.device.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Select.Single<ni.device.Key, ni.device.Device | undefined>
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
      triggerProps={{ renderEndContent: renderStatus, ...triggerProps }}
    >
      {({ key, ...p }) => <ListItem key={key} {...p} />}
    </Select.Single>
  );
};

/** Lists and reads NI devices from the typed device table. */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectSingle,
  resourceID: ni.device.resourceID,
  retrieve: async (client, key) => {
    const { rack, identifier } = await client.ni.devices.retrieve({ key });
    return { rack, configured: identifier != null };
  },
};
