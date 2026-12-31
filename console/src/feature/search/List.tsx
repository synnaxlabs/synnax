// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List as Base } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Resource } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useEffect, useState } from "react";

import { useRanked } from "@/feature/search/useRanked";
import { CoreScope } from "@/platform/core-scope";
import { CSS } from "@/platform/css";
import { Palette } from "@/platform/palette";
import type { Search } from "@/platform/search";

const emptyContent = (
  <Text.Text status="disabled" center level="h4">
    <Icon.Resources />
    No resources found
  </Text.Text>
);

export interface ListProps extends Palette.ListProps<resource.Resource> {
  items: Search.ListItems;
}

// Says that the results are not all. Its tooltip names the Core that did not answer.
const AwayLine = (): ReactElement | null => {
  if (CoreScope.useAway().length === 0) return null;
  return (
    <Tooltip.Dialog location="top">
      <CoreScope.AwayDetail message="Some results are missing" />
      <Status.Summary
        variant="warning"
        level="small"
        message="Some results are missing"
        className={CSS.BE("palette", "footer")}
      />
    </Tooltip.Dialog>
  );
};

interface OfCoreProps {
  itemKey: string;
  children: ReactNode;
}

// Points its children at the Core that has the result.
const OfCore = ({ itemKey, children }: OfCoreProps): ReactNode => {
  const core = CoreScope.coreOf(itemKey);
  const partner = CoreScope.usePartners().find((p) => p.core === core);
  if (partner == null) return children;
  return (
    <CoreScope.Page core={partner.core} client={partner.client}>
      {children}
    </CoreScope.Page>
  );
};

interface ListItemProps extends Base.ItemProps<string>, Pick<ListProps, "items"> {}

const ListItem = ({ items, ...props }: ListItemProps): ReactElement | null => {
  const item = Base.useItem<string, resource.Resource>(props.itemKey);
  if (item == null) return null;
  const Item = items[item.id.type];
  if (Item == null) return null;
  return (
    <OfCore itemKey={props.itemKey}>
      <Item {...props} />
    </OfCore>
  );
};

interface HighlightProps {
  itemKey: string;
  onChange: (key: string) => void;
}

// The palette mounts the pane anew for each highlighted result.
const Highlight = ({ itemKey, onChange }: HighlightProps): null => {
  useEffect(() => onChange(itemKey), [itemKey]);
  return null;
};

interface PartProps extends Pick<ListProps, "items"> {
  itemKey: string;
  part: "Pane" | "ContextMenu";
}

const Part = ({ items, itemKey, part }: PartProps): ReactElement | null => {
  const item = Base.useItem<string, resource.Resource>(itemKey);
  if (item == null) return null;
  const Component = items[item.id.type]?.[part];
  if (Component == null) return null;
  return (
    <OfCore itemKey={itemKey}>
      <Component item={item} />
    </OfCore>
  );
};

const PAGE_SIZE = 20;
const RANKED_LIMIT = 100;

export const List = ({ items, ...rest }: ListProps): ReactElement => {
  const listItem = ({ key, ...props }: Base.ItemProps<string>) => (
    <ListItem key={key} {...props} items={items} />
  );
  const ranked = useRanked(record.keys(items), RANKED_LIMIT);
  const pane = ({ itemKey }: Palette.PaneProps) => (
    <>
      <Highlight itemKey={itemKey} onChange={ranked.onHighlight} />
      <Part items={items} itemKey={itemKey} part="Pane" />
    </>
  );
  const menu: Menu.ContextMenuProps["menu"] = ({ keys }) =>
    keys.length === 1 ? (
      <Part key={keys[0]} items={items} itemKey={keys[0]} part="ContextMenu" />
    ) : null;
  const listProps = Resource.useList({
    query: { types: record.keys(items) },
    pageSize: PAGE_SIZE,
  });
  const linked = CoreScope.usePartners().length > 0;
  const [term, setTerm] = useState("");
  const shown =
    linked && term.trim() !== ""
      ? { ...listProps, ...ranked, subscribe: undefined, more: undefined }
      : listProps;
  const search = (next: string) => {
    setTerm(next);
    if (linked) ranked.search(next);
    if (!linked || next.trim() === "") listProps.search(next);
  };
  return (
    <Palette.BaseList
      emptyContent={shown.answered && emptyContent}
      listItem={listItem}
      pane={pane}
      menu={menu}
      {...shown}
      search={search}
      footer={term.trim() !== "" && <AwayLine />}
      {...rest}
    />
  );
};
List.displayName = "Search.List";
