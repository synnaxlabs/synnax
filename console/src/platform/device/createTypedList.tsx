// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { project, Synnax } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Flux, Project, Status } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import type { ComponentType, ReactElement, ReactNode } from "react";
import type { z } from "zod";

import { CSS } from "@/platform/css";
import type { SelectListProps } from "@/platform/device/Select";

/** A record of a typed device table, such as a Modbus server. */
export interface TypedRecord extends record.Keyed<string> {
  name: string;
  /** The project that holds the record. Absent when global. */
  project?: project.Key;
  status?: Status.ConnectionStatus;
}

export interface CreateTypedListArgs<Q, E extends TypedRecord, I> {
  /** The table of the records, as in `client.modbus.servers`. */
  source: (client: Synnax) => Flux.ListSource<Q, E, I>;
  /** The plural noun for the records in status text, such as "Modbus servers". */
  name: string;
  /** What the select calls one record, such as "Modbus server". */
  resourceName: string;
  /** Parses a selected record, so the trigger can show its status. */
  schema: z.ZodType<{ status?: Status.ConnectionStatus }>;
  /** The CSS block of the list, such as `modbus-server-select`. */
  block: string;
  /** Renders the line under the name of a record. */
  detail?: (item: E) => ReactNode;
  /** Replaces the item that the list renders for each record. */
  Item?: ComponentType<List.ItemRenderProps<string>>;
}

/** Matches the height of an item in the CSS of each list. */
const ITEM_HEIGHT = 48;

const BASE_QUERY = { includeStatus: true } as const;

/**
 * Returns the list of a select that reads a typed device table. Each item shows the
 * name, a detail line, and the status of a record. In a document, the list leaves out
 * the records of other projects.
 */
export const createTypedList = <Q, E extends TypedRecord, I>({
  source,
  name,
  resourceName: defaultResourceName,
  schema,
  block,
  detail,
  Item,
}: CreateTypedListArgs<Q, E, I>): ComponentType<SelectListProps> => {
  const DefaultItem = (props: List.ItemRenderProps<string>): ReactElement | null => {
    const item = List.useItem<string, E>(props.itemKey);
    if (item == null) return null;
    return (
      <Select.Item {...props} className={CSS.BE(block, "item")} align="center">
        <Flex.Box y grow className={CSS.BE(block, "item-text")}>
          <Select.ItemName itemKey={props.itemKey}>{item.name}</Select.ItemName>
          {detail?.(item)}
        </Flex.Box>
        <Project.GlobalMark record={item} />
        <Status.Indicator status={item.status} tooltipLocation="left" />
      </Select.Item>
    );
  };
  const ListItem = Item ?? DefaultItem;
  const dialogProps = { className: CSS.BE(block, "dialog") };
  const renderStatus = (entry: unknown): ReactElement | undefined => {
    const parsed = schema.safeParse(entry);
    return parsed.success ? (
      <Status.ConnectionBadge status={parsed.data.status} />
    ) : undefined;
  };
  const TypedList = ({
    value,
    onChange,
    triggerProps,
    resourceName = defaultResourceName,
    ...rest
  }: SelectListProps): ReactElement => {
    const where = Project.useDocumentWhere(undefined);
    const { data, getItem, subscribe, status, more, search } = Flux.useList<Q, E, I>(
      source,
      {
        name,
        query: { ...BASE_QUERY, ...(where != null && { where }) } as Q,
        itemQuery: (key: string) => ({ ...BASE_QUERY, key }) as I,
      },
    );
    return (
      <Select.Single<string, E | undefined>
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
        dialogProps={dialogProps}
        triggerProps={{ renderEndContent: renderStatus, ...triggerProps }}
      >
        {({ key, ...p }) => <ListItem key={key} {...p} />}
      </Select.Single>
    );
  };
  return TypedList;
};
