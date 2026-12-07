// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/labjack/device/SelectTyped.css";

import { labjack } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Device as PDevice, Flux, Status } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { useMultiple } from "@/feature/labjack/device/queries";
import { CSS } from "@/platform/css";
import type { Device } from "@/platform/device";

const ListItem = (props: List.ItemRenderProps<labjack.device.Key>) => {
  const { itemKey } = props;
  const item = List.useItem<labjack.device.Key, labjack.device.Device>(itemKey);
  if (item == null) return null;
  const { name, model, connection, status } = item;
  return (
    <Select.Item
      {...props}
      className={CSS.BE("labjack-device-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("labjack-device-select", "item-text")}>
        <Text.Text el="span" overflow="fade">
          {name}
        </Text.Text>
        <Text.Text el="span" level="small" color={9} overflow="fade">
          {`${model.toUpperCase()} · ${connection}`}
        </Text.Text>
      </Flex.Box>
      <Status.Indicator status={status} tooltipLocation="left" />
    </Select.Item>
  );
};

const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("labjack-device-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = labjack.device.deviceZ.safeParse(entry);
  return parsed.success ? (
    <PDevice.StatusBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

const SelectList = ({
  value,
  onChange,
  resourceName = "LabJack device",
  ...rest
}: Device.SelectListProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    labjack.device.RetrieveRequest,
    labjack.device.Device,
    labjack.device.RetrieveSingleParams
  >((client) => client.labjack.devices, {
    name: "LabJack devices",
    query: BASE_QUERY,
    itemQuery: (key: labjack.device.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Select.Single<labjack.device.Key, labjack.device.Device | undefined>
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
      triggerProps={{ renderEndContent: renderStatus }}
    >
      {({ key, ...p }) => <ListItem key={key} {...p} />}
    </Select.Single>
  );
};

/** Lists and reads LabJack devices from the typed device table. */
export const TYPED_SOURCE: Device.SelectSource = {
  List: SelectList,
  retrieve: async (client, key) => {
    const { rack, identifier } = await client.labjack.devices.retrieve({ key });
    return { rack, configured: identifier !== "" };
  },
};

const TypedAny = ({ children }: Device.AnyProps): ReactElement =>
  children(useMultiple({ limit: 1 }).length > 0);

/** Reads the typed LabJack devices for a task form with no device. */
export const TYPED_NONE_SELECTED_SOURCE: Device.NoneSelectedSource = {
  retrieve: TYPED_SOURCE.retrieve,
  Any: TypedAny,
};
