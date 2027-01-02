// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/enumeration/Select.css";

import type { enumeration, Synnax } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { Colors } from "@/enumeration/Colors";
import { OptionMenu, useHasOptionMenu } from "@/enumeration/Edit";
import { Flux } from "@/flux";
import { Project } from "@/project";

const ListItem = ({
  itemKey,
  ...rest
}: List.ItemRenderProps<enumeration.Key>): ReactElement | null => {
  const item = List.useItem<enumeration.Key, enumeration.Enumeration>(itemKey);
  if (item == null) return null;
  // The entries are a preview, so the option takes the name of the enumeration alone.
  return (
    <Select.Item itemKey={itemKey} {...rest} align="center" aria-label={item.name}>
      <Icon.Enumeration />
      <Text.Text el="span" overflow="fade" grow>
        {item.name}
      </Text.Text>
      <Entries entries={item.entries} />
    </Select.Item>
  );
};

const ENTRIES_CLASS = CSS.BE("enumeration-select", "entries");

interface EntriesProps {
  entries: enumeration.Entry[];
}

// An entry with no name has no text, so only named entries show.
const Entries = ({ entries }: EntriesProps): ReactElement | null => {
  const names = entries.flatMap(({ name }) => (name.trim() === "" ? [] : [name]));
  if (names.length === 0) return null;
  return (
    <Text.Text
      el="span"
      level="small"
      color={9}
      overflow="fade"
      className={ENTRIES_CLASS}
    >
      {names.join(", ")}
    </Text.Text>
  );
};

const listItemRenderProp = Component.renderProp(ListItem);
const optionMenuRenderProp = Component.renderProp(OptionMenu);

const renderColors = (entry: unknown): ReactElement | null =>
  entry == null ? null : (
    <Colors entries={(entry as enumeration.Enumeration).entries} />
  );

const CLASS = CSS.B("enumeration-select");
const DIALOG_CLASS = CSS.BE("enumeration-select", "dialog");

export interface SelectSingleProps
  extends
    Omit<
      Select.SingleProps<enumeration.Key, enumeration.Enumeration | undefined>,
      "data" | "resourceName" | "subscribe" | "children"
    >,
    Omit<
      Flux.UseListParams<enumeration.RetrieveMultipleParams, enumeration.Enumeration>,
      "name"
    > {}

/** Picks an enumeration. In a document, it leaves out those of other projects. */
export const SelectSingle = ({
  filter,
  query,
  ...rest
}: SelectSingleProps): ReactElement => {
  const where = Project.useDocumentWhere(query?.where);
  const { data, getItem, subscribe, status, more, search } = Flux.useList(
    (client: Synnax) => client.enumerations,
    {
      name: "enumerations",
      query:
        query === null
          ? null
          : { order: { field: "name" }, ...query, ...(where != null && { where }) },
      filter,
    },
  );
  const hasMenu = useHasOptionMenu();
  return (
    <Select.Single<enumeration.Key, enumeration.Enumeration | undefined>
      getItem={getItem}
      onFetchMore={more}
      onSearch={search}
      status={status}
      icon={<Icon.Enumeration />}
      menu={optionMenuRenderProp}
      hasMenu={hasMenu}
      // The search, two actions, and the edit view take most of the default height.
      maxHeight={480}
      {...rest}
      className={CSS.cls(CLASS, rest.className)}
      triggerProps={{ renderEndContent: renderColors, ...rest.triggerProps }}
      dialogProps={{
        ...rest.dialogProps,
        className: CSS.cls(DIALOG_CLASS, rest.dialogProps?.className),
      }}
      data={data}
      resourceName="enumeration"
      subscribe={subscribe}
    >
      {listItemRenderProp}
    </Select.Single>
  );
};
