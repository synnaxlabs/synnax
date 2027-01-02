// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { group, schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Group, Project, Schematic } from "@synnaxlabs/pluto";
import { type ReactElement, useEffect, useState } from "react";
import * as z from "zod";

import { Symbol } from "@/feature/schematic/symbol";
import { useSymbolChange } from "@/feature/schematic/toolbar/SymbolChange";
import {
  ChangeContext,
  isCustom,
  itemsOf,
  STATIC_ITEMS,
  type StaticItem,
  symbolCell,
  SymbolGrid,
  type SymbolGridProps,
  type SymbolItem,
} from "@/feature/schematic/toolbar/SymbolGrid";
import {
  CustomGroupItem,
  GroupContextMenu,
  GroupItem,
  useCreateGroup,
} from "@/feature/schematic/toolbar/SymbolGroups";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Toolbar } from "@/platform/toolbar";
import { Session } from "@/session";

// SET_ITEMS holds the static symbols of each set, which a search looks through.
const SET_ITEMS: Record<Schematic.Node.SymbolSet, StaticItem[]> = {
  full: itemsOf(Schematic.Node.SET_GROUPS.full),
  iso: itemsOf(Schematic.Node.SET_GROUPS.iso),
};

interface ListProps extends Pick<SymbolGridProps, "onSelectGroup"> {}

interface GroupListProps extends ListProps {
  groupKey: string;
}

const StaticList = ({ groupKey, onSelectGroup }: GroupListProps): ReactElement => {
  const { data, getItem } = List.useStaticData<string, StaticItem>({
    data: itemsOf(Schematic.Node.GROUPS.filter((g) => g.key === groupKey)),
  });
  return <SymbolGrid data={data} getItem={getItem} onSelectGroup={onSelectGroup} />;
};

// The key of the cell that ends a custom group's grid and creates a symbol in it.
const NEW_SYMBOL_KEY = "new-symbol";

interface NewSymbolCellProps {
  groupKey: string;
}

const NewSymbolCell = ({ groupKey }: NewSymbolCellProps): ReactElement => {
  const openEdit = Symbol.Edit.useModal();
  return (
    <Button.Button
      variant="text"
      y
      align="center"
      gap="tiny"
      textColor={9}
      className={CSS.cls(
        Toolbar.PALETTE_ITEM_CLASS,
        CSS.BE("schematic-symbols", "button"),
      )}
      onClick={() => openEdit({ group: groupKey })}
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
      }}
    >
      <Flex.Box align="center" justify="center" grow>
        <Icon.Add />
      </Flex.Box>
      <Text.Text level="small" justify="center">
        Create symbol
      </Text.Text>
    </Button.Button>
  );
};

const CustomList = ({ groupKey, onSelectGroup }: GroupListProps): ReactElement => {
  const { data, getItem, subscribe, more, answered } = Schematic.Symbol.useList({
    query: { groups: [groupKey] },
  });
  const canCreate = Access.useCreateGranted(schematic.symbol.TYPE_RESOURCE_ID);
  const cells = canCreate && answered ? [...data, NEW_SYMBOL_KEY] : data;
  return (
    <SymbolGrid
      data={cells}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
      onSelectGroup={onSelectGroup}
      emptyContent={answered && <Empty.Action message="No symbols found" />}
      cell={(props) =>
        props.itemKey === NEW_SYMBOL_KEY ? (
          <NewSymbolCell key={props.key} groupKey={groupKey} />
        ) : (
          symbolCell(props)
        )
      }
    />
  );
};

interface SearchListProps extends ListProps {
  searchTerm: string;
  set: Schematic.Node.SymbolSet;
}

const SearchList = ({
  searchTerm,
  set,
  onSelectGroup,
}: SearchListProps): ReactElement => {
  const remote = Schematic.Symbol.useList();
  const staticData = List.useStaticData<string, StaticItem>({ data: SET_ITEMS[set] });
  const combined = List.useCombinedData<string, SymbolItem>({
    first: staticData,
    second: remote,
  });
  const { search: searchRemote } = remote;
  const { search: searchStatic } = staticData;
  useEffect(() => {
    searchRemote(searchTerm);
    searchStatic(searchTerm);
  }, [searchRemote, searchStatic, searchTerm]);
  return <SymbolGrid {...combined} onSelectGroup={onSelectGroup} />;
};

// The key of Recent in the list of groups.
const RECENT_KEY = "recent";

const STATIC_KEYS = new Set(STATIC_ITEMS.map(({ key }) => key));

const isListed = (key: string): boolean => STATIC_KEYS.has(key) || isCustom(key);

/**
 * useRecentKeys returns the symbols placed last, newest first, then the symbols that
 * the schematic already holds, last placed first.
 */
const useRecentKeys = (): string[] => {
  const session = Session.Schematic.useSelectRecentSymbols();
  const configs = Schematic.useAllConfigs();
  const placed: string[] = [];
  for (const config of Object.values(configs)) {
    if (!Schematic.Node.isConfig(config) || Schematic.Node.GroupBox.isConfig(config))
      continue;
    const key = Schematic.Node.symbolKey(config);
    placed.push(Schematic.Node.ALIASES.get(key) ?? key);
  }
  placed.reverse();
  return [...new Set([...session, ...placed])].filter(isListed);
};

/**
 * useRecentSymbols returns the recent symbols that exist, as list data. It reads the
 * custom ones by key, so a deleted symbol drops out of the list and its count.
 */
const useRecentSymbols = (): List.FrameProps<string, SymbolItem> => {
  const keys = useRecentKeys();
  // The list cache keys a query by the order of its keys, so a sorted query reads
  // nothing again when a placement only moves a symbol up the list.
  const custom = keys.filter(isCustom).toSorted();
  // A deleted symbol gives its place to the next key, so the read takes every key.
  const remote = Schematic.Symbol.useList({
    query: custom.length === 0 ? null : { key: custom },
    initialSize: custom.length,
    eager: true,
  });
  const staticData = List.useStaticData<string, StaticItem>({ data: STATIC_ITEMS });
  const { data, getItem, subscribe } = List.useCombinedData<string, SymbolItem>({
    first: staticData,
    second: remote,
  });
  const listed = new Set(data);
  return {
    data: keys
      .filter((k) => listed.has(k))
      .slice(0, Session.Schematic.MAX_RECENT_SYMBOLS),
    getItem,
    subscribe,
  };
};

/** RecentItem is the entry of Recent in the list of groups. */
const RecentItem = (): ReactElement => {
  const { data } = useRecentSymbols();
  return (
    <GroupItem
      itemKey={RECENT_KEY}
      name="Recent"
      icon={<Icon.Time />}
      count={data.length}
    />
  );
};

/** RecentList shows the symbols placed last, built-in or custom. */
const RecentList = ({ onSelectGroup }: ListProps): ReactElement => {
  const recent = useRecentSymbols();
  return (
    <SymbolGrid
      {...recent}
      onSelectGroup={onSelectGroup}
      emptyContent={
        <Flex.Box
          x
          align="center"
          justify="center"
          grow
          className={CSS.BE("schematic", "symbols", "empty")}
        >
          <Text.Text level="small" color={8}>
            Symbols you place show here.
          </Text.Text>
        </Flex.Box>
      }
    />
  );
};

const SET_TOOLTIPS: Record<Schematic.Node.SymbolSet, string> = {
  full: "Show the detailed symbols",
  iso: "Show the ISO symbols",
};

interface SetChoiceProps extends Input.Control<Schematic.Node.SymbolSet> {}

/** SetChoice picks the set of built-in symbols that the tab offers. */
const SetChoice = ({ value, onChange }: SetChoiceProps): ReactElement => (
  <Select.Buttons<Schematic.Node.SymbolSet>
    value={value}
    onChange={onChange}
    aria-label="Symbol set"
    className={CSS.BE("schematic", "symbols", "set")}
  >
    {Schematic.Node.symbolSetZ.options.map((set) => (
      <Select.Item<Schematic.Node.SymbolSet>
        key={set}
        itemKey={set}
        size="small"
        tooltip={SET_TOOLTIPS[set]}
      >
        {Schematic.Node.SET_NAMES[set]}
      </Select.Item>
    ))}
  </Select.Buttons>
);

export interface SymbolSearchProps extends Input.Control<string> {}

/**
 * SymbolSearch holds the search field and the set switch of the symbols tab. The
 * toolbar shows it in its header, beside the schematic's name.
 */
export const SymbolSearch = ({ value, onChange }: SymbolSearchProps): ReactElement => {
  const dispatch = Session.useDispatch();
  const key = Schematic.useKey();
  const set = Session.Schematic.useSelectSymbolSet({ key });
  return (
    <Flex.Box
      x
      align="center"
      gap="small"
      className={CSS.BE("schematic", "symbol-search")}
    >
      <Input.Text
        value={value}
        onChange={onChange}
        placeholder="Search symbols"
        startContent={<Icon.Search />}
        size="small"
        level="p"
        variant="text"
        className={CSS.BE("schematic", "symbol-search", "field")}
      />
      <SetChoice
        value={set}
        onChange={(next) =>
          dispatch(Session.Schematic.setSymbolSet({ key, set: next }))
        }
      />
    </Flex.Box>
  );
};

export interface SymbolsProps {
  /** The text of the search field in the toolbar header. */
  searchTerm: string;
  onSearchTermChange: (term: string) => void;
}

/**
 * Symbols lists the groups of symbols down its left edge, with the symbols that the
 * search finds or the picked group holds to their right. While a change of the selected
 * symbols is on, a click on a symbol changes them in place of adding one.
 */
export const Symbols = ({
  searchTerm,
  onSearchTermChange,
}: SymbolsProps): ReactElement => {
  const change = useSymbolChange();
  const dispatch = Session.useDispatch();
  const key = Schematic.useKey();
  const project = Schematic.useProject();
  const groupKey = Session.Schematic.useSelectSelectedSymbolGroup({ key });
  const set = Session.Schematic.useSelectSymbolSet({ key });
  const customResult = Group.useResultList(Schematic.Symbol.GROUP_QUERY);
  const [recentOpen, setRecentOpen] = useState(false);
  const menuProps = Menu.useContextMenu();
  const createGroup = useCreateGroup();
  const handleError = Status.useErrorHandler();
  const canCreateGroup = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const groups = Schematic.Node.SET_GROUPS[set];
  const custom = customResult.variant === "success" ? customResult.data : [];
  // A group that left the list (a deleted group, or one of another set) shows the
  // set's first group until the user picks again.
  const listed = z.validate(group.keyZ, groupKey)
    ? customResult.variant !== "success" || custom.some((g) => g.key === groupKey)
    : groups.some((g) => g.key === groupKey);
  const shown = listed ? groupKey : groups[0].key;
  const searching = searchTerm.length > 0;
  let value: string | undefined = recentOpen ? RECENT_KEY : shown;
  if (searching) value = undefined;
  const handleSelect = (next: string) => {
    onSearchTermChange("");
    if (next === RECENT_KEY) {
      setRecentOpen(true);
      return;
    }
    setRecentOpen(false);
    dispatch(Session.Schematic.setSelectedSymbolGroup({ key, group: next }));
  };
  const handleCreateGroup = () =>
    handleError(async () => {
      const created = await createGroup({ offerImport: true });
      if (created != null) handleSelect(created);
    }, "Failed to create folder");
  let list: ReactElement;
  if (searching)
    list = (
      <SearchList searchTerm={searchTerm} set={set} onSelectGroup={handleSelect} />
    );
  else if (recentOpen) list = <RecentList onSelectGroup={handleSelect} />;
  else if (z.validate(group.keyZ, shown))
    list = <CustomList key={shown} groupKey={shown} onSelectGroup={handleSelect} />;
  else list = <StaticList key={shown} groupKey={shown} onSelectGroup={handleSelect} />;
  return (
    <Project.DocumentProvider value={project}>
      <ChangeContext value={change}>
        <Toolbar.Palette
          x
          className={CSS.BE("schematic", "symbols")}
          changing={change != null}
        >
          <Flex.Box y empty className={CSS.BE("schematic", "symbols", "groups")}>
            <Menu.ContextMenu
              {...menuProps}
              menu={(props) => <GroupContextMenu {...props} groups={custom} />}
            >
              <div
                className={CSS.BE("schematic", "symbols", "groups-scroll")}
                onContextMenu={menuProps.open}
              >
                <Menu.Menu value={value} onChange={handleSelect} level="small">
                  <RecentItem />
                  {groups.map(({ key: itemKey, name, Icon: GroupIcon, symbols }) => (
                    <GroupItem
                      key={itemKey}
                      itemKey={itemKey}
                      name={name}
                      icon={<GroupIcon />}
                      count={symbols.length}
                    />
                  ))}
                  {custom.map((item) => (
                    <CustomGroupItem key={item.key} item={item} />
                  ))}
                </Menu.Menu>
              </div>
            </Menu.ContextMenu>
            {canCreateGroup && (
              <Button.CreateListItem
                size="small"
                className={CSS.BE("schematic", "symbols", "groups-create")}
                onClick={handleCreateGroup}
              >
                Create folder
              </Button.CreateListItem>
            )}
          </Flex.Box>
          <Flex.Box y empty grow className={CSS.BE("schematic", "symbols", "main")}>
            {list}
          </Flex.Box>
        </Toolbar.Palette>
      </ChangeContext>
    </Project.DocumentProvider>
  );
};
