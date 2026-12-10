// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/device/Select.css";

import type { device } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { type RetrieveMultipleQuery, useList } from "@/device/queries";
import type { Flux } from "@/flux";
import { Location } from "@/location";
import { Status } from "@/status";
import { ConnectionBadge } from "@/status/ConnectionBadge";

interface ListItemProps extends List.ItemRenderProps<device.Key> {
  locationFormat?: Location.Format;
  statusHidden?: boolean;
}

const ListItem = ({
  itemKey,
  locationFormat,
  statusHidden = false,
  ...rest
}: ListItemProps) => {
  const item = List.useItem<device.Key, device.Device>(itemKey);
  if (item == null) return null;
  const { name, location, status } = item;
  return (
    <Select.Item
      itemKey={itemKey}
      {...rest}
      className={CSS.BE("device", "list-item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("device", "list-item-text")}>
        <Text.Text
          el="span"
          overflow="fade"
          className={CSS.BE("device", "list-item-name")}
        >
          {name}
        </Text.Text>
        {location !== "" && (
          <Location.Location
            value={location}
            format={locationFormat}
            className={CSS.BE("device", "list-item-location")}
          />
        )}
      </Flex.Box>
      {!statusHidden && <Status.Indicator status={status} tooltipLocation="left" />}
    </Select.Item>
  );
};

// Matches the item height in Select.css.
const ITEM_HEIGHT = 48;

const DEVICE_ICON = <Icon.Device />;

const DIALOG_PROPS = { className: CSS.BE("device-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined =>
  entry == null ? undefined : (
    <ConnectionBadge status={(entry as device.Device).status} />
  );

export interface SelectSingleProps
  extends
    Omit<
      Select.SingleProps<device.Key, device.Device | undefined>,
      "resourceName" | "data" | "getItem" | "subscribe" | "children" | "itemHeight"
    >,
    Omit<Flux.UseListParams<RetrieveMultipleQuery, device.Device>, "name"> {
  /** What the select calls a device, such as "connection". Defaults to "device". */
  resourceName?: string;
  /** How the location of each listed device reads. */
  locationFormat?: Location.Format;
  /** Hides the status of each device, for devices with no connection to report. */
  statusHidden?: boolean;
}

/** Selects one device. The trigger shows the selected device's status. */
export const SelectSingle = ({
  filter,
  query,
  triggerProps,
  icon = DEVICE_ICON,
  resourceName = "device",
  locationFormat,
  statusHidden = false,
  ...rest
}: SelectSingleProps): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = useList({
    filter,
    query,
  });
  return (
    <Select.Single<device.Key, device.Device | undefined>
      resourceName={resourceName}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
      onSearch={search}
      status={status}
      icon={icon}
      itemHeight={ITEM_HEIGHT}
      dialogProps={DIALOG_PROPS}
      triggerProps={{
        renderEndContent: statusHidden ? undefined : renderStatus,
        ...triggerProps,
      }}
      {...rest}
    >
      {({ key, ...p }) => (
        <ListItem
          key={key}
          {...p}
          locationFormat={locationFormat}
          statusHidden={statusHidden}
        />
      )}
    </Select.Single>
  );
};
