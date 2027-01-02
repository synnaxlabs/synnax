// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/ethercat/slave/Select.css";

import { ethercat } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Flux, Location, Project, Status } from "@synnaxlabs/pluto";
import { deep, primitive } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { HARDWARE } from "@/feature/ethercat/device/hardware";
import { formatLocation } from "@/feature/ethercat/device/location";
import { useRetrieve as useMaster } from "@/feature/ethercat/master/queries";
import { slotOf } from "@/feature/ethercat/slave/hardware";
import { useRetrieve } from "@/feature/ethercat/slave/queries";
import { CSS } from "@/platform/css";
import type { Device } from "@/platform/device";

const root = deep.path<{
  config: { channels: (ethercat.ReadChannel | ethercat.WriteChannel)[] };
}>();

const ListItem = (props: List.ItemRenderProps<ethercat.slave.Key>) => {
  const item = List.useItem<ethercat.slave.Key, ethercat.slave.Slave>(props.itemKey);
  const { data: master } = useMaster(item == null ? null : { key: item.master });
  if (item == null) return null;
  const slot = master == null ? null : slotOf(master, item.key);
  return (
    <Select.Item
      {...props}
      className={CSS.BE("ethercat-slave-select", "item")}
      align="center"
    >
      <Flex.Box y grow className={CSS.BE("ethercat-slave-select", "item-text")}>
        <Select.ItemName itemKey={props.itemKey}>{item.name}</Select.ItemName>
        {slot != null && (
          <Location.Location
            value={formatLocation("", slot)}
            format={HARDWARE.location}
          />
        )}
      </Flex.Box>
      <Project.GlobalMark record={item} />
      <Status.Indicator status={item.status} tooltipLocation="left" />
    </Select.Item>
  );
};

// Matches the item height in Select.css.
const ITEM_HEIGHT = 48;

const DIALOG_PROPS = { className: CSS.BE("ethercat-slave-select", "dialog") };

const renderStatus = (entry: unknown): ReactElement | undefined => {
  const parsed = ethercat.slave.slaveZ.safeParse(entry);
  return parsed.success ? (
    <Status.ConnectionBadge status={parsed.data.status} />
  ) : undefined;
};

const BASE_QUERY = { includeStatus: true } as const;

export interface SelectListProps extends Device.SelectListProps {
  /** Keeps the slaves of one master. Defaults to the slaves of every master. */
  master?: ethercat.master.Key;
}

/** Selects an EtherCAT slave. */
export const SelectList = ({
  value,
  onChange,
  triggerProps,
  resourceName = "EtherCAT slave",
  master,
  ...rest
}: SelectListProps): ReactElement => {
  const filter = Project.useDocumentFilter();
  const { data, getItem, subscribe, status, more, search } = Flux.useList<
    ethercat.slave.RetrieveRequest,
    ethercat.slave.Slave,
    ethercat.slave.RetrieveSingleParams
  >((client) => client.ethercat.slaves, {
    name: "EtherCAT slaves",
    query:
      master == null
        ? BASE_QUERY
        : { ...BASE_QUERY, where: { master: { eq: master } } },
    filter,
    itemQuery: (key: ethercat.slave.Key) => ({ ...BASE_QUERY, key }),
  });
  return (
    <Select.Single<ethercat.slave.Key, ethercat.slave.Slave | undefined>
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

// A task runs on one bus, so the list keeps the slaves of the master of the first
// channel's slave.
const TaskSelectList = (props: Device.SelectListProps): ReactElement => {
  const channels = Form.useFieldValue(root.config.channels, { optional: true }) ?? [];
  const first = channels.find(({ device }) => !primitive.isZero(device))?.device;
  const { data } = useRetrieve(first == null ? null : { key: first });
  return <SelectList {...props} master={data?.master} />;
};

/** Lists and reads EtherCAT slaves from the typed slave table. */
export const SELECT_SOURCE: Device.SelectSource = {
  List: TaskSelectList,
  resourceID: ethercat.slave.resourceID,
  retrieve: async (client, key) => {
    const { rack, identifier } = await client.ethercat.slaves.retrieve({ key });
    return { rack, configured: identifier !== "" };
  },
};
