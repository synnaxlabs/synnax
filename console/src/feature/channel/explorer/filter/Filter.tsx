// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, group } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux, Group, Telem } from "@synnaxlabs/pluto";
import { DataType } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { View } from "@/platform/view";

/** @returns one or two names, or else a count of the noun. */
const summarize = (names: string[], noun: string): string =>
  names.length > 0 && names.length <= 2 ? names.join(", ") : `${names.length} ${noun}`;

const AnyOf = <V,>({ value }: View.Filter.ConditionProps<V[]>): ReactElement => (
  <View.Filter.ChipOperator>
    {value.length === 1 ? "is" : "is any of"}
  </View.Filter.ChipOperator>
);

/** @returns the names of the groups from the top down to the group with the key. */
export const groupPath = (key: group.Key, groups: group.Group[]): string[] => {
  const byKey = new Map(groups.map((g) => [g.key, g]));
  const names: string[] = [];
  let current = byKey.get(key);
  while (current != null) {
    names.unshift(current.name);
    const parent = current.parent;
    current = parent?.type === "group" ? byKey.get(parent.key) : undefined;
  }
  return names;
};

const GroupItem = ({
  itemKey,
  ...rest
}: List.ItemRenderProps<group.Key>): ReactElement | null => {
  const item = List.useItem<group.Key, group.Group>(itemKey);
  const above = Group.useResultAncestors({ keys: [itemKey] }).data;
  if (item == null) return null;
  const parents = groupPath(itemKey, above ?? []).slice(0, -1);
  return (
    <Select.Item<group.Key> itemKey={itemKey} {...rest}>
      <Icon.Group />
      {item.name}
      {parents.length > 0 && (
        <Text.Text level="small" color={9} overflow="fade">
          {parents.join(" / ")}
        </Text.Text>
      )}
    </Select.Item>
  );
};

const groupItem = Component.renderProp(GroupItem);

const GroupPicker = ({
  value,
  onChange,
}: View.Filter.PickerProps<group.Key[]>): ReactElement => {
  const { data, getItem, subscribe, status, more, search } = Flux.useList(
    (client) => client.groups,
    { name: "groups", query: { scope: "channel", order: { field: "name" } } },
  );
  return (
    <Select.Frame<group.Key, group.Group | undefined>
      multiple
      value={value ?? []}
      onChange={(next: group.Key[]) => onChange(next.length === 0 ? null : next)}
      data={data}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
    >
      <Select.Dialog surface="menu" aria-label="Groups">
        <Select.Body<group.Key> resourceName="group" onSearch={search} status={status}>
          {groupItem}
        </Select.Body>
      </Select.Dialog>
    </Select.Frame>
  );
};

const GroupValue = ({
  value,
}: View.Filter.ConditionProps<group.Key[]>): ReactElement => {
  // A filter keeps the key of a deleted group, so the chip names only the groups that
  // still exist. Only a read that succeeds can tell that none of them does.
  const { variant, data: groups = [] } = Group.useResultList({ key: { in: value } });
  if (groups.length === 0) {
    if (variant === "success") return <>Deleted group</>;
    if (variant === "error") return <>Unavailable group</>;
    return <Icon.Loading />;
  }
  return (
    <>
      {summarize(
        groups.map(({ name }) => name),
        "groups",
      )}
    </>
  );
};

const GROUP: View.Filter.Property<channel.Where, group.Key[]> = {
  name: "Group",
  icon: Icon.Group,
  decode: (node) =>
    View.Filter.soleField(node) === "within" &&
    node.within != null &&
    node.within.length > 0
      ? node.within
      : null,
  encode: (within) => ({ within }),
  Picker: GroupPicker,
  Operator: AnyOf,
  Value: GroupValue,
};

const DATA_TYPES = DataType.ALL;

const nameOf = (dataType: string): string =>
  Telem.resolveDataTypeName(new DataType(dataType));

const DataTypePicker = ({
  value,
  onChange,
}: View.Filter.PickerProps<string[]>): ReactElement => (
  <Select.Frame<string, undefined>
    multiple
    value={value ?? []}
    onChange={(next: string[]) => onChange(next.length === 0 ? null : next)}
  >
    <Select.Dialog surface="menu" aria-label="Data types">
      <Select.List>
        {DATA_TYPES.map((d) => {
          const DataTypeIcon = Telem.resolveDataTypeIcon(d);
          return (
            <Select.Item<string> key={d.toString()} itemKey={d.toString()}>
              {DataTypeIcon != null && <DataTypeIcon />}
              {Telem.resolveDataTypeName(d)}
            </Select.Item>
          );
        })}
      </Select.List>
    </Select.Dialog>
  </Select.Frame>
);

const DATA_TYPE: View.Filter.Property<channel.Where, string[]> = {
  name: "Data type",
  icon: Icon.Binary,
  decode: (node) => {
    if (View.Filter.soleField(node) !== "dataType" || node.dataType == null)
      return null;
    const { eq, in: types } = node.dataType;
    const crude = eq != null ? [eq] : (types ?? []);
    return crude.length === 0 ? null : crude.map((t) => new DataType(t).toString());
  },
  encode: (types) => ({ dataType: { in: types.map((t) => new DataType(t)) } }),
  Picker: DataTypePicker,
  Operator: AnyOf,
  Value: ({ value }) => <>{summarize(value.map(nameOf), "data types")}</>,
};

type Kind = "virtual" | "stored";

const KindPicker = ({
  value,
  onChange,
}: View.Filter.PickerProps<Kind>): ReactElement => (
  <Select.Frame<Kind, undefined>
    value={value ?? undefined}
    onChange={(next: Kind) => onChange(next)}
  >
    <Select.Dialog surface="menu" aria-label="Kinds">
      <Select.List>
        <Select.Item<Kind> itemKey="virtual">
          <Icon.Virtual />
          Virtual
        </Select.Item>
        <Select.Item<Kind> itemKey="stored">
          <Icon.Channel />
          Not virtual
        </Select.Item>
      </Select.List>
    </Select.Dialog>
  </Select.Frame>
);

const KIND: View.Filter.Property<channel.Where, Kind> = {
  name: "Kind",
  icon: Icon.Virtual,
  decode: (node) => {
    if (View.Filter.soleField(node) !== "virtual" || node.virtual == null) return null;
    return node.virtual ? "virtual" : "stored";
  },
  encode: (kind) => ({ virtual: kind === "virtual" }),
  Picker: KindPicker,
  Operator: ({ value }) => (
    <View.Filter.ChipOperator>
      {value === "virtual" ? "is" : "is not"}
    </View.Filter.ChipOperator>
  ),
  Value: () => <>Virtual</>,
};

/** The properties a channel view filters by. */
export const PROPERTIES: View.Filter.Properties<channel.Where> = {
  within: GROUP,
  dataType: DATA_TYPE,
  virtual: KIND,
};
