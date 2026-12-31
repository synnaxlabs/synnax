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
import { Flux } from "@synnaxlabs/pluto";
import { destructor, type record, strings } from "@synnaxlabs/x";
import {
  Fragment,
  type MouseEvent,
  type ReactElement,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from "react";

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
  /** Whether data is an answer. Only a list that answers after the search has it. */
  answered?: boolean;
  /** The term of the last search that ended, in an answer or a failure. */
  settledTerm?: string;
  more?: () => void;
  inputPlaceholder: ReactElement;
  /** Renders the details and actions of the highlighted result beside the list. */
  pane?: Component.RenderProp<PaneProps>;
  /** A line below the results that holds for all of them. */
  footer?: ReactNode;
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
  answered,
  settledTerm,
  more,
  prefix = "",
  inputPlaceholder,
  emptyContent,
  onChange,
  value,
  pane,
  menu,
  footer,
  ...rest
}: BaseListProps<E>) => {
  const menuProps = Menu.useContextMenu();
  const { close } = Dialog.useContext();
  // The search field keeps the focus while the palette is open, so the palette's
  // commands beat the ones of the workspace behind it.
  const inputRef = useRef<HTMLInputElement>(null);
  const [searched, setSearched] = useState<string>();
  const runSearch = (v: string) => {
    const next = strings.trimPrefix(v, prefix);
    setSearched(next);
    search(next);
  };
  const handleChange = (v: string) => {
    onChange(v);
    runSearch(v);
  };
  // A list can mount with text, as when a person pastes ">theme" into the search.
  useEffect(() => {
    if (value !== prefix) runSearch(value);
  }, []);
  let searchVariant: Select.SearchVariant = "success";
  if (answered != null && searched != null)
    searchVariant = Flux.searchVariant({ answered, settledTerm }, searched);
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
            onChange={handleChange}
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
          {footer}
        </Select.Frame>
      </Shortcut.Area>
    </Term>
  );
};
