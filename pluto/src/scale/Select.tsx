// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/scale/Select.css";

import type { scale, Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { createContext, type ReactElement, use } from "react";

import { CSS } from "@/css";
import { Flux } from "@/flux";
import { Project } from "@/project";
import { useDue } from "@/scale/due";
import { fits } from "@/scale/fits";
import { Units } from "@/scale/Units";

const RawUnitContext = createContext("");
RawUnitContext.displayName = "Scale.RawUnitContext";

const ListItem = ({
  itemKey,
  ...rest
}: List.ItemRenderProps<scale.Key>): ReactElement | null => {
  const item = List.useItem<scale.Key, scale.Scale>(itemKey);
  const due = useDue(item);
  const rawUnit = use(RawUnitContext);
  if (item == null) return null;
  return (
    <Select.Item itemKey={itemKey} {...rest} align="center" aria-label={item.name}>
      <Icon.Scale />
      <Text.Text
        el="span"
        overflow="fade"
        grow
        color={fits(item, rawUnit) ? undefined : 8}
      >
        {item.name}
      </Text.Text>
      {due?.overdue === true && (
        <Text.Text el="span" level="small" status="warning">
          Overdue
        </Text.Text>
      )}
      <Units scale={item} />
      <Project.GlobalMark record={item} />
    </Select.Item>
  );
};

const listItemRenderProp = Component.renderProp(ListItem);

const DIALOG_CLASS = CSS.BE("scale-select", "dialog");

export interface SelectSingleProps extends Omit<
  Select.SingleProps<scale.Key, scale.Scale | undefined>,
  "data" | "resourceName" | "subscribe" | "children"
> {
  /**
   * The unit of the input that the scale is for, or empty when nobody knows it. A scale
   * that takes another unit shows dimmed.
   */
  rawUnit?: string;
}

/** Picks a scale. In a document, it leaves out those of other projects. */
export const SelectSingle = ({
  rawUnit = "",
  ...rest
}: SelectSingleProps): ReactElement => {
  const where = Project.useDocumentWhere<scale.WhereInput>(undefined);
  const { data, getItem, subscribe, status, more, search } = Flux.useList(
    (client: Synnax) => client.scales,
    {
      name: "scales",
      query: { order: { field: "name" }, ...(where != null && { where }) },
    },
  );
  return (
    <RawUnitContext value={rawUnit}>
      <Select.Single<scale.Key, scale.Scale | undefined>
        getItem={getItem}
        onFetchMore={more}
        onSearch={search}
        status={status}
        icon={<Icon.Scale />}
        {...rest}
        dialogProps={{
          ...rest.dialogProps,
          className: CSS.cls(DIALOG_CLASS, rest.dialogProps?.className),
        }}
        data={data}
        resourceName="scale"
        subscribe={subscribe}
      >
        {listItemRenderProp}
      </Select.Single>
    </RawUnitContext>
  );
};
