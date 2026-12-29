// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/palette/List.css";

import type { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import type { Status } from "@synnaxlabs/lyra/status";
import { destructor, type record, strings } from "@synnaxlabs/x";
import { Fragment, type MouseEvent, type ReactElement, useRef, useState } from "react";

import { CSS } from "@/platform/css";
import { Stale } from "@/platform/palette/stale";

const [Term, useTermContext] = context.create<string>({
  defaultValue: "",
  displayName: "Palette.Term",
});

/** @returns the search term without its prefix, or undefined when it is blank. */
export const useTerm = (): string | undefined => {
  const term = useTermContext().trim();
  return term === "" ? undefined : term;
};

export interface PaneProps {
  /** The key of the highlighted result. A new key mounts a new pane. */
  itemKey: string;
}

export interface BaseListProps<E extends record.Keyed<string>>
  extends
    Pick<List.FrameProps<string, E>, "getItem" | "subscribe">,
    Input.Control<string>,
    Pick<List.ItemsProps<string>, "emptyContent"> {
  data: string[];
  prefix?: string;
  listItem: Component.RenderProp<List.ItemProps<string>>;
  search: (term: string) => void;
  /** The term that data answers, when an answer can come after the search. */
  searchTerm?: string;
  /** The status of the search, whose error gives the keys back to the list. */
  status?: Status.Status;
  more?: () => void;
  inputPlaceholder: ReactElement;
  /** Renders the details and actions of the highlighted result beside the list. */
  pane?: Component.RenderProp<PaneProps>;
  /** Renders the menu of a result. */
  menu?: Menu.ContextMenuProps["menu"];
}

export interface ListProps<E extends record.Keyed<string>> extends Pick<
  BaseListProps<E>,
  "inputPlaceholder" | "onChange" | "value"
> {}

export interface ListItemProps extends Select.ItemProps<string> {}

// The row's own onSelect runs its action from onClick, so the frame's selection still
// runs first and closes the palette.
export const ListItem = ({ onSelect, itemKey, ...rest }: Select.ItemProps<string>) => {
  const handleClick = (e: MouseEvent<HTMLElement>) => onSelect?.(itemKey, e);
  return (
    <Select.Item
      justify="between"
      align="center"
      onClick={handleClick}
      itemKey={itemKey}
      {...rest}
    />
  );
};

const ITEM_HEIGHT = 36;
// The results of a list with no pane, which is then as tall as a list with one.
const DISPLAY_ITEMS = 13;

interface PaneFrameProps {
  pane: Component.RenderProp<PaneProps>;
}

const PaneFrame = ({ pane }: PaneFrameProps): ReactElement => {
  const hovered = Select.useHovered<string>();
  return (
    <Flex.Box
      y
      gap={0}
      className={CSS.cls(
        CSS.BE("palette", "pane"),
        hovered == null && CSS.BEM("palette", "pane", "empty"),
      )}
    >
      {hovered != null && (
        <Fragment key={hovered}>{pane({ itemKey: hovered })}</Fragment>
      )}
    </Flex.Box>
  );
};

export const BaseList = <E extends record.Keyed<string>>({
  listItem,
  search,
  searchTerm,
  status,
  more,
  prefix = "",
  inputPlaceholder,
  emptyContent,
  onChange,
  value,
  pane,
  menu,
  ...rest
}: BaseListProps<E>) => {
  const menuProps = Menu.useContextMenu();
  const { close } = Dialog.useContext();
  // The search field keeps the focus while the palette is open, so the palette's
  // commands beat the ones of the workspace behind it.
  const inputRef = useRef<HTMLInputElement>(null);
  // The last term this list searched, which a palette that opens with text has not.
  const [searched, setSearched] = useState<string>();
  const handleSearch = (v: string) => {
    const next = strings.trimPrefix(v, prefix);
    onChange(v);
    setSearched(next);
    search(next);
  };
  let searchVariant: Select.SearchVariant = "success";
  if (searchTerm != null && searched != null && searchTerm !== searched)
    searchVariant = status?.variant === "error" ? "error" : "loading";
  return (
    <Term value={strings.trimPrefix(value, prefix)}>
      <Shortcut.Area active focus={inputRef}>
        <Select.Frame<string, E>
          {...rest}
          onChange={destructor.NOOP}
          onFetchMore={more}
          itemHeight={ITEM_HEIGHT}
          initialHover={0}
          searchText={value}
          searchVariant={searchVariant}
          closeDialogOnSelect
          virtual
        >
          {menu != null && (
            <Menu.ContextMenu menu={menu} {...menuProps} onClick={close} />
          )}
          <Input.Search
            ref={inputRef}
            className={CSS.BE("palette", "input")}
            placeholder={inputPlaceholder}
            size="huge"
            flush
            bordered={false}
            onChange={handleSearch}
            value={value}
            autoComplete="off"
            full="x"
          />
          <Flex.Box
            x
            gap={0}
            className={CSS.cls(
              CSS.BE("palette", "body"),
              pane != null && CSS.BEM("palette", "body", "paned"),
            )}
            onContextMenu={menu != null ? menuProps.open : undefined}
          >
            <List.Scroll
              className={CSS.BE("palette", "list")}
              displayItems={pane == null ? DISPLAY_ITEMS : undefined}
              animateHeight={pane == null}
            >
              <List.Items emptyContent={emptyContent}>{listItem}</List.Items>
            </List.Scroll>
            {pane != null && (
              <Stale value={searchVariant === "loading"}>
                <PaneFrame pane={pane} />
              </Stale>
            )}
          </Flex.Box>
        </Select.Frame>
      </Shortcut.Area>
    </Term>
  );
};
