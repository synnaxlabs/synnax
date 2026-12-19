// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, group, imex, schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Component } from "@synnaxlabs/lyra/component";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Group, Schematic, Synnax } from "@synnaxlabs/pluto";
import { id, uuid } from "@synnaxlabs/x";
import {
  createContext,
  type DragEvent,
  type MouseEvent,
  type ReactElement,
  use,
  useEffect,
  useState,
} from "react";
import * as z from "zod";

import { Symbol } from "@/feature/schematic/symbol";
import { PreviewBox } from "@/feature/schematic/toolbar/PreviewBox";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Export } from "@/platform/export";
import { Modals } from "@/platform/modals";
import { Session } from "@/session";

const HAUL_DRAG_PROPS: Haul.UseDragProps = {
  type: "Diagram-Elements",
  key: "symbols",
};

export interface SymbolsChangeProps {
  /** The symbol that every symbol to change draws, if they all draw the same one. */
  value?: string;
  /** Takes the picked symbol, with its spec when it draws as a symbol node. */
  onChange: <V extends Schematic.Node.Variant>(
    input: Schematic.Node.Input<V>,
    spec?: schematic.symbol.Spec,
  ) => void;
}

const ChangeContext = createContext<SymbolsChangeProps | undefined>(undefined);
ChangeContext.displayName = "Symbols.ChangeContext";

const createSymbolParams = (
  ref: schematic.symbol.Ref,
  label: string,
): Schematic.AddNodeProps<"symbol"> => ({
  key: id.create(),
  config: {
    variant: "symbol",
    spec: ref,
    label:
      ref.type === "builtin" && Schematic.Node.labelInside(ref.name)
        ? { label, orientation: "center" }
        : { label },
  },
});

/** A symbol of the toolbar that the Console holds: a built-in or another element. */
interface StaticItem {
  key: string;
  name: string;
  label: string;
}

const createStaticItem = (key: string): StaticItem => {
  const name = Schematic.Node.builtinName(key);
  const label = Schematic.Node.builtinLabel(key);
  if (name != null && label != null) return { key, name, label };
  const spec = Schematic.Node.resolveSpec(key);
  return { key, name: spec.name, label: spec.label ?? spec.name };
};

const itemsOf = (groups: Schematic.Node.Group[]): StaticItem[] =>
  [...new Set(groups.flatMap((g) => g.symbols))].map(createStaticItem);

const STATIC_ITEMS: StaticItem[] = itemsOf(Schematic.Node.GROUPS);

// SET_ITEMS holds the static symbols of each set, which a search looks through.
const SET_ITEMS: Record<Schematic.Node.SymbolSet, StaticItem[]> = {
  full: itemsOf(Schematic.Node.SET_GROUPS.full),
  iso: itemsOf(Schematic.Node.SET_GROUPS.iso),
};

const SymbolPreview = Schematic.Node.REGISTRY.symbol.Preview;

// A preview reads no source, so no state draws muted and a valve draws hollow.
const NO_VALUES: Schematic.Node.Custom.StateValues = new Map();

const createSymbolPreviewConfig = (ref: schematic.symbol.Ref) =>
  Schematic.Node.createConfig({ variant: "symbol", spec: ref });

const StaticListItem = (props: List.ItemProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const addNode = Schematic.useAddNode();
  const { startDrag, onDragEnd } = Haul.useDrag(HAUL_DRAG_PROPS);
  const variant = itemKey as Schematic.Node.Variant;
  const item = List.useItem<string, StaticItem>(itemKey);
  const change = use(ChangeContext);
  const builtin = Schematic.Node.BUILTINS.get(itemKey);
  const paints = Schematic.Node.Custom.usePaints(builtin, NO_VALUES, { builtin: true });
  if (item == null) return null;
  const ref: schematic.symbol.Ref = { type: "builtin", name: itemKey };
  let preview: ReactElement;
  let dragPreview: ReactElement;
  if (builtin != null) {
    const config = createSymbolPreviewConfig(ref);
    preview = <SymbolPreview {...config} />;
    // The drag preview renders once, so it draws the spec with no symbol node. A valve
    // draws in the box its node keeps, so the drop puts it where the preview shows it.
    dragPreview = Schematic.Node.isJunction(config) ? (
      <SymbolPreview {...config} scale={1} />
    ) : (
      <Schematic.Node.Primitive.Div orientation="left">
        <Schematic.Node.Custom.Drawing
          spec={builtin}
          paints={paints}
          builtin
          frame={Schematic.Node.frameOf(itemKey)}
        />
      </Schematic.Node.Primitive.Div>
    );
  } else {
    const { Preview } = Schematic.Node.resolveSpec(variant);
    const config = Schematic.Node.createConfig({ variant });
    preview = <Preview {...config} />;
    dragPreview = <Preview {...config} scale={1} />;
  }
  const createParams = (): Schematic.AddNodeProps<"symbol"> | Schematic.AddNodeProps =>
    builtin != null
      ? createSymbolParams(ref, item.label)
      : { key: id.create(), config: { variant } };
  const handleAddNode = () => addNode(createParams());
  const handleDragStart = (event: DragEvent<HTMLElement>) =>
    startDrag({
      event,
      items: [Schematic.createHaulItem(createParams())],
      preview: dragPreview,
      anchor: "corner",
    });
  return (
    <List.Item
      className={CSS.BE("schematic-symbols", "button")}
      align="center"
      gap="tiny"
      draggable={change == null}
      selected={change?.value === variant}
      onDragStart={handleDragStart}
      onDragEnd={onDragEnd}
      onClick={
        change == null
          ? handleAddNode
          : () => change.onChange(createParams().config, builtin)
      }
      y
      {...props}
    >
      <PreviewBox>{preview}</PreviewBox>
      <Text.Text level="small" lineClamp={2}>
        {item.name}
      </Text.Text>
    </List.Item>
  );
};

const staticListItem = Component.renderProp(StaticListItem);

export interface SymbolListProps {
  groupKey: group.Key;
}

interface CreateGroupOptions {
  /** Offers an import of a group from a file in place of a name. */
  offerImport?: boolean;
}

/** useCreateGroup asks for a name and creates a custom symbol group with it. */
const useCreateGroup = (): ((
  options?: CreateGroupOptions,
) => Promise<group.Key | undefined>) => {
  const { updateAsync } = Group.useCreate();
  const rename = Modals.useRename();
  const importGroup = Symbol.useImportGroup();
  return async ({ offerImport = false } = {}) => {
    const name = await rename({
      initialValue: "",
      allowEmpty: false,
      title: "Schematic.Symbol.Group.Create",
      icon: <Icon.Group />,
      action: "Create",
      alternative: offerImport
        ? { label: "Import group", icon: <Icon.Import />, onClick: () => importGroup() }
        : undefined,
    });
    if (name == null || name.length === 0) return undefined;
    const key = uuid.create();
    const created = await updateAsync({
      key,
      name,
      scope: schematic.symbol.TYPE_RESOURCE_ID.type,
    });
    return created ? key : undefined;
  };
};

interface DuplicateToProps {
  name: string;
  spec: schematic.symbol.Spec;
  onSelectGroup: (group: group.Key) => void;
}

/** DuplicateTo copies a built-in symbol into a custom group and opens the copy. */
const DuplicateTo = ({
  name,
  spec,
  onSelectGroup,
}: DuplicateToProps): ReactElement | null => {
  const client = Synnax.use();
  const groups = Group.useResultList(Schematic.Symbol.GROUP_QUERY);
  const canCreateGroup = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const createGroup = useCreateGroup();
  const openEdit = Symbol.Edit.useModal();
  const handleError = Status.useErrorHandler();
  const duplicate = async (key: group.Key | undefined) => {
    if (key == null) return;
    if (client == null) throw new DisconnectedError();
    const copy = await client.schematics.symbols.create({
      name: `${name} (copy)`,
      group: key,
      data: spec,
    });
    onSelectGroup(key);
    openEdit({ symbolKey: copy.key });
  };
  const list = groups.variant === "success" ? groups.data : [];
  const handleDuplicate = (key?: group.Key) =>
    handleError(
      async () => await duplicate(key ?? (await createGroup())),
      "Failed to duplicate symbol",
    );
  if (list.length === 0 && !canCreateGroup) return null;
  return (
    <Menu.Sub itemKey="duplicateTo" textValue="Duplicate to">
      <Menu.SubTrigger>
        <Icon.Copy />
        Duplicate to
      </Menu.SubTrigger>
      <Menu.Dialog aria-label="Duplicate to">
        <Menu.Menu gap="small">
          {list.map((g) => (
            <Menu.Item
              key={g.key}
              itemKey={g.key}
              onClick={() => handleDuplicate(g.key)}
            >
              <Icon.Group />
              {g.name}
            </Menu.Item>
          ))}
          {canCreateGroup && (
            <Menu.Item itemKey="newGroup" onClick={() => handleDuplicate()}>
              <Icon.Add />
              New group…
            </Menu.Item>
          )}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};

interface StaticSymbolListContextMenuProps extends Menu.ContextMenuMenuProps {
  onSelectGroup: (group: group.Key) => void;
}

const StaticSymbolListContextMenu = ({
  keys,
  onSelectGroup,
}: StaticSymbolListContextMenuProps): ReactElement => {
  const variant = keys[0];
  const item = List.useItem<string, StaticItem>(variant);
  const spec = Schematic.Node.BUILTINS.get(variant);
  const canCreate = Access.useCreateGranted(schematic.symbol.TYPE_RESOURCE_ID);
  return (
    <ContextMenu.Menu>
      {canCreate && item != null && spec != null && (
        <DuplicateTo name={item.name} spec={spec} onSelectGroup={onSelectGroup} />
      )}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

interface StaticSymbolListProps extends SymbolListProps {
  onSelectGroup: (group: group.Key) => void;
}

const StaticSymbolList = ({
  groupKey,
  onSelectGroup,
}: StaticSymbolListProps): ReactElement => {
  const g = Schematic.Node.GROUPS.find((g) => g.key === groupKey);
  const symbols = STATIC_ITEMS.filter((s) => g?.symbols.includes(s.key));
  const { data, getItem } = List.useStaticData<string, StaticItem>({ data: symbols });
  const menuProps = Menu.useContextMenu();
  return (
    <List.Frame<string, StaticItem> data={data} getItem={getItem}>
      <Menu.ContextMenu
        {...menuProps}
        menu={(props) => (
          <StaticSymbolListContextMenu {...props} onSelectGroup={onSelectGroup} />
        )}
      >
        <List.Scroll
          x
          className={CSS.BE("schematic", "symbols", "group")}
          onContextMenu={menuProps.open}
          wrap
        >
          <List.Items>{staticListItem}</List.Items>
        </List.Scroll>
      </Menu.ContextMenu>
    </List.Frame>
  );
};

export interface RemoteListItemProps extends List.ItemProps<string> {}

const RemoteListItem = (props: RemoteListItemProps): ReactElement | null => {
  const { itemKey } = props;
  const symbol = List.useItem<string, schematic.symbol.Symbol>(itemKey);
  const paints = Schematic.Node.Custom.usePaints(symbol?.data, NO_VALUES);
  const addNode = Schematic.useAddNode();
  const { startDrag, onDragEnd } = Haul.useDrag(HAUL_DRAG_PROPS);

  const change = use(ChangeContext);
  const { update: rename } = Schematic.Symbol.useRename();
  const canRename = Access.useUpdateGranted(schematic.symbol.resourceID(itemKey));
  const handleRename = (name: string) => rename({ key: itemKey, name });

  if (symbol == null) return null;
  const ref: schematic.symbol.Ref = { type: "custom", key: itemKey };
  const createParams = (): Schematic.AddNodeProps<"symbol"> =>
    createSymbolParams(ref, symbol.name);
  const handleAddNode = () => addNode(createParams());
  // The node's own drawing reads the symbol through a hook, which a preview cannot.
  const handleDragStart = (event: DragEvent<HTMLElement>) =>
    startDrag({
      event,
      items: [Schematic.createHaulItem(createParams())],
      preview: (
        <Schematic.Node.Primitive.Div orientation="left">
          <Schematic.Node.Custom.Drawing spec={symbol.data} paints={paints} />
        </Schematic.Node.Primitive.Div>
      ),
      anchor: "corner",
    });

  return (
    <List.Item
      className={CSS.BE("schematic-symbols", "button")}
      align="center"
      gap="tiny"
      draggable={change == null}
      selected={change?.value === itemKey}
      onDragStart={handleDragStart}
      onDragEnd={onDragEnd}
      onClick={
        change == null
          ? handleAddNode
          : () => change.onChange(createParams().config, symbol.data)
      }
      y
      {...props}
    >
      <PreviewBox>
        <SymbolPreview {...createSymbolPreviewConfig(ref)} />
      </PreviewBox>
      <Text.MaybeEditable
        id={List.itemNameID(itemKey)}
        level="small"
        value={symbol.name}
        allowDoubleClick={false}
        lineClamp={2}
        onChange={canRename ? handleRename : undefined}
      />
    </List.Item>
  );
};

const remoteListItem = Component.renderProp(RemoteListItem);

const RemoteSymbolListContextMenu = ({
  ...rest
}: Menu.ContextMenuMenuProps): ReactElement => {
  const firstKey = rest.keys[0];
  const item = List.useItem<schematic.symbol.Key, schematic.symbol.Symbol>(firstKey);
  const canRename = Access.useUpdateGranted(schematic.symbol.resourceID(firstKey));
  const canDelete = Access.useDeleteGranted(schematic.symbol.resourceID(firstKey));
  const confirmDelete = Modals.useConfirmDelete({
    type: "Symbol",
    title: "Schematic.Symbol.Delete",
    icon: "Schematic",
  });
  const openEdit = Symbol.Edit.useModal();
  const exportSymbol = Export.useResource();
  const del = Schematic.Symbol.useDelete({
    beforeUpdate: async () => {
      if (item == null) return false;
      return await confirmDelete({ name: item.name });
    },
  });
  const handleEdit = () => {
    openEdit({ symbolKey: firstKey });
  };
  return (
    <ContextMenu.Menu>
      <Menu.Item itemKey="edit" onClick={handleEdit}>
        <Icon.Edit />
        Edit
      </Menu.Item>
      {canRename && (
        <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(firstKey))} />
      )}
      <Menu.Divider />
      <Export.ContextMenuItem
        onClick={() => exportSymbol(schematic.symbol.resourceID(firstKey))}
      />
      <Menu.Divider />
      {canDelete && <ContextMenu.DeleteItem onClick={() => del.update(firstKey)} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

const useCreateSymbol = (selectedGroup: string) => {
  const openEdit = Symbol.Edit.useModal();
  const handleCreateSymbol = () => {
    openEdit({ group: selectedGroup });
  };
  return handleCreateSymbol;
};

// The key of the cell that ends a custom group's grid and creates a symbol in it.
const NEW_SYMBOL_KEY = "new-symbol";

interface NewSymbolCellProps {
  groupKey: string;
}

const NewSymbolCell = ({ groupKey }: NewSymbolCellProps): ReactElement => {
  const createSymbol = useCreateSymbol(groupKey);
  return (
    <Button.Button
      variant="text"
      y
      align="center"
      gap="tiny"
      textColor={9}
      className={CSS.cls(
        CSS.BE("schematic-symbols", "button"),
        CSS.BE("schematic-symbols", "new"),
      )}
      onClick={createSymbol}
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
      }}
    >
      <Flex.Box align="center" justify="center" grow>
        <Icon.Add />
      </Flex.Box>
      <Text.Text level="small" justify="center">
        New symbol
      </Text.Text>
    </Button.Button>
  );
};

const RemoteSymbolList = ({ groupKey }: SymbolListProps): ReactElement => {
  const { data, getItem, subscribe, more, answered } = Schematic.Symbol.useList({
    query: { groups: [groupKey] },
  });
  const canCreate = Access.useCreateGranted(schematic.symbol.TYPE_RESOURCE_ID);
  const menuProps = Menu.useContextMenu();
  const cells = canCreate && answered ? [...data, NEW_SYMBOL_KEY] : data;
  const renderCell = (props: List.ItemRenderProps<string>): ReactElement | null =>
    props.itemKey === NEW_SYMBOL_KEY ? (
      <NewSymbolCell key={props.key} groupKey={groupKey} />
    ) : (
      remoteListItem(props)
    );
  return (
    <List.Frame<string, schematic.symbol.Symbol>
      data={cells}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
    >
      <Menu.ContextMenu
        {...menuProps}
        menu={(props) => <RemoteSymbolListContextMenu {...props} />}
      >
        <List.Scroll
          x
          className={CSS.BE("schematic", "symbols", "group")}
          onContextMenu={menuProps.open}
          wrap
        >
          <List.Items
            emptyContent={answered && <Empty.Action message="No symbols found" />}
          >
            {renderCell}
          </List.Items>
        </List.Scroll>
      </Menu.ContextMenu>
    </List.Frame>
  );
};

interface SearchSymbolListProps {
  searchTerm: string;
  set: Schematic.Node.SymbolSet;
  onSelectGroup: (group: group.Key) => void;
}

const SearchSymbolListContextMenu = (
  props: StaticSymbolListContextMenuProps,
): ReactElement =>
  z.validate(schematic.symbol.keyZ, props.keys[0]) ? (
    <RemoteSymbolListContextMenu {...props} />
  ) : (
    <StaticSymbolListContextMenu {...props} />
  );

const SearchListItem = (props: List.ItemProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<string, StaticItem | schematic.symbol.Symbol>(itemKey);
  if (item == null) return null;
  const isRemote = z.validate(schematic.symbol.keyZ, itemKey);
  if (isRemote) return <RemoteListItem {...props} />;
  return <StaticListItem {...props} />;
};

const searchListItem = Component.renderProp(SearchListItem);

const SearchSymbolList = ({
  searchTerm,
  set,
  onSelectGroup,
}: SearchSymbolListProps): ReactElement => {
  const remote = Schematic.Symbol.useList();
  const staticData = List.useStaticData<string, StaticItem>({
    data: SET_ITEMS[set],
  });
  const { data, getItem, subscribe } = List.useCombinedData<
    string,
    StaticItem | schematic.symbol.Symbol
  >({ first: staticData, second: remote });
  const { search: searchRemote } = remote;
  const { search: searchStatic } = staticData;
  useEffect(() => {
    searchRemote(searchTerm);
    searchStatic(searchTerm);
  }, [searchRemote, searchStatic, searchTerm]);
  const menuProps = Menu.useContextMenu();
  return (
    <List.Frame<string, StaticItem | schematic.symbol.Symbol>
      data={data}
      getItem={getItem}
      subscribe={subscribe}
    >
      <Menu.ContextMenu
        {...menuProps}
        menu={(props) => (
          <SearchSymbolListContextMenu {...props} onSelectGroup={onSelectGroup} />
        )}
      >
        <List.Scroll
          x
          className={CSS.BE("schematic", "symbols", "group")}
          onContextMenu={menuProps.open}
          wrap
        >
          <List.Items>{searchListItem}</List.Items>
        </List.Scroll>
      </Menu.ContextMenu>
    </List.Frame>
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

const RECENT_KEY = "recent";
const MAX_RECENT = 20;
const STATIC_KEYS = new Set(STATIC_ITEMS.map(({ key }) => key));

const isListed = (key: string): boolean =>
  STATIC_KEYS.has(key) || z.validate(schematic.symbol.keyZ, key);

/**
 * useRecentKeys returns the symbols placed last, newest first, then the symbols that
 * the schematic already holds, last placed first.
 */
const useRecentKeys = (): string[] => {
  const session = Session.Schematic.useSelectRecentSymbols();
  const configs = Schematic.useAllConfigs();
  const placed: string[] = [];
  Object.values(configs).forEach((config) => {
    if (
      !Schematic.Node.isConfig(config) ||
      config.variant === Schematic.Node.GroupBox.VARIANT
    )
      return;
    const key = Schematic.Node.symbolKey(config);
    placed.push(Schematic.Node.ALIASES.get(key) ?? key);
  });
  placed.reverse();
  return [...new Set([...session, ...placed])].filter(isListed).slice(0, MAX_RECENT);
};

type RecentSymbols = List.FrameProps<string, StaticItem | schematic.symbol.Symbol>;

/**
 * useRecentSymbols returns the recent symbols that exist, as list data. It reads the
 * custom ones by key, so a deleted symbol drops out of the list and its count.
 */
const useRecentSymbols = (): RecentSymbols => {
  const keys = useRecentKeys();
  // The list cache keys a query by the order of its keys, so a sorted query reads
  // nothing again when a placement only moves a symbol up the list.
  const custom = keys.filter((k) => z.validate(schematic.symbol.keyZ, k)).toSorted();
  const remote = Schematic.Symbol.useList({
    query: custom.length === 0 ? null : { key: custom },
    eager: true,
  });
  const staticData = List.useStaticData<string, StaticItem>({ data: STATIC_ITEMS });
  const { data, getItem, subscribe } = List.useCombinedData<
    string,
    StaticItem | schematic.symbol.Symbol
  >({ first: staticData, second: remote });
  const listed = new Set(data);
  return { data: keys.filter((k) => listed.has(k)), getItem, subscribe };
};

const BUTTON_SELECTOR = `.${CSS.BE("schematic-symbols", "button")}`;

// A list item carries its key as its id, so one handler on the tab sees every use.
const symbolOf = (target: EventTarget): string | undefined => {
  if (!(target instanceof Element)) return undefined;
  const key = target.closest(BUTTON_SELECTOR)?.id;
  return key == null || key.length === 0 ? undefined : key;
};

interface RecentSymbolListProps {
  symbols: RecentSymbols;
  onSelectGroup: (group: group.Key) => void;
}

/** RecentSymbolList lists the given symbols, built-in or custom, in the given order. */
const RecentSymbolList = ({
  symbols: { data, getItem, subscribe },
  onSelectGroup,
}: RecentSymbolListProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  return (
    <List.Frame<string, StaticItem | schematic.symbol.Symbol>
      data={data}
      getItem={getItem}
      subscribe={subscribe}
    >
      <Menu.ContextMenu
        {...menuProps}
        menu={(props) => (
          <SearchSymbolListContextMenu {...props} onSelectGroup={onSelectGroup} />
        )}
      >
        <List.Scroll
          x
          className={CSS.BE("schematic", "symbols", "group")}
          onContextMenu={menuProps.open}
          wrap
        >
          <List.Items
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
          >
            {searchListItem}
          </List.Items>
        </List.Scroll>
      </Menu.ContextMenu>
    </List.Frame>
  );
};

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

interface GroupItemProps {
  itemKey: string;
  name: string;
  icon: ReactElement;
  count: number;
}

const GroupItem = ({ itemKey, name, icon, count }: GroupItemProps): ReactElement => (
  <Menu.Item
    itemKey={itemKey}
    size="small"
    gap="small"
    textValue={name}
    className={CSS.BE("schematic", "symbols", "groups-item")}
  >
    {icon}
    <Text.Text
      level="small"
      overflow="fade"
      className={CSS.BE("schematic", "symbols", "groups-name")}
    >
      {name}
    </Text.Text>
    <Text.Text
      level="small"
      color={7}
      className={CSS.BE("schematic", "symbols", "count")}
    >
      {count}
    </Text.Text>
  </Menu.Item>
);

// A click inside an active rename would bubble to the item and select the group.
const stopClicksWhileEditing = (e: MouseEvent<HTMLElement>): void => {
  if (e.target instanceof HTMLElement && e.target.isContentEditable)
    e.stopPropagation();
};

interface CustomGroupItemProps {
  item: group.Group;
}

const CustomGroupItem = ({ item }: CustomGroupItemProps): ReactElement => {
  const { update: rename } = Group.useRename();
  const canRename = Access.useUpdateGranted(group.resourceID(item.key));
  const handleRename = (name: string) => rename({ key: item.key, name });
  return (
    <Menu.Item
      itemKey={item.key}
      size="small"
      gap="small"
      textValue={item.name}
      className={CSS.cls(
        CSS.BE("schematic", "symbols", "groups-item"),
        Menu.CONTEXT_TARGET,
      )}
      data-menu-key={item.key}
      onClickCapture={stopClicksWhileEditing}
    >
      <Icon.Group />
      <Text.MaybeEditable
        id={List.itemNameID(item.key)}
        level="small"
        value={item.name}
        allowDoubleClick={false}
        overflow="fade"
        onChange={canRename ? handleRename : undefined}
        className={CSS.BE("schematic", "symbols", "groups-name")}
      />
    </Menu.Item>
  );
};

interface GroupContextMenuProps extends Menu.ContextMenuMenuProps {
  groups: group.Group[];
}

const GroupContextMenu = ({
  keys,
  groups,
}: GroupContextMenuProps): ReactElement | null => {
  const firstKey = keys[0];
  const item = groups.find(({ key }) => key === firstKey);
  const canRename = Access.useUpdateGranted(group.resourceID(firstKey));
  const canDelete = Access.useDeleteGranted(group.resourceID(firstKey));
  const exportGroup = Export.use();
  const deleteSymbolGroup = Symbol.useDeleteGroup();
  if (item == null) return null;
  return (
    <ContextMenu.Menu>
      {canRename && (
        <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(item.key))} />
      )}
      <Menu.Divider />
      <Export.ContextMenuItem
        onClick={() =>
          exportGroup({
            stream: (client) =>
              client.schematics.symbols.exportGroup(item.key, imex.JSON_OPTIONS),
            name: item.name,
            extension: "zip",
          })
        }
      />
      <Menu.Divider />
      {canDelete && <ContextMenu.DeleteItem onClick={() => deleteSymbolGroup(item)} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

export interface SymbolsProps {
  /** Makes a click on a symbol change the given symbols in place of adding one. */
  change?: SymbolsChangeProps;
  /** The text of the search field in the toolbar header. */
  searchTerm: string;
  onSearchTermChange: (term: string) => void;
}

/**
 * Symbols lists the groups of symbols down its left edge, with the symbols that the
 * search finds or the picked group holds to their right.
 */
export const Symbols = ({
  change,
  searchTerm,
  onSearchTermChange,
}: SymbolsProps): ReactElement => {
  const dispatch = Session.useDispatch();
  const key = Schematic.useKey();
  const groupKey = Session.Schematic.useSelectSelectedSymbolGroup({ key });
  const set = Session.Schematic.useSelectSymbolSet({ key });
  const customResult = Group.useResultList(Schematic.Symbol.GROUP_QUERY);
  const recent = useRecentSymbols();
  const [recentOpen, setRecentOpen] = useState(false);
  const menuProps = Menu.useContextMenu();
  const createGroup = useCreateGroup();
  const handleError = Status.useErrorHandler();
  const canCreateGroup = Access.useCreateGranted(group.TYPE_RESOURCE_ID);
  const groups = Schematic.Node.SET_GROUPS[set];
  const custom = customResult.variant === "success" ? customResult.data : [];
  // A group that left the list (a deleted group, or one of another set) shows the
  // set's first group until the user picks again.
  const isCustom = z.validate(group.keyZ, groupKey);
  const listed = isCustom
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
    }, "Failed to create group");
  const recordUse = (target: EventTarget) => {
    const symbol = symbolOf(target);
    if (symbol != null) dispatch(Session.Schematic.recordSymbolUse({ symbol }));
  };
  let list: ReactElement;
  if (searching)
    list = (
      <SearchSymbolList
        searchTerm={searchTerm}
        set={set}
        onSelectGroup={handleSelect}
      />
    );
  else if (recentOpen)
    list = <RecentSymbolList symbols={recent} onSelectGroup={handleSelect} />;
  else if (z.validate(group.keyZ, shown))
    list = <RemoteSymbolList key={shown} groupKey={shown} />;
  else
    list = (
      <StaticSymbolList key={shown} groupKey={shown} onSelectGroup={handleSelect} />
    );
  return (
    <ChangeContext value={change}>
      <Flex.Box
        x
        empty
        className={CSS.cls(
          CSS.BE("schematic", "symbols"),
          change != null && CSS.M("changing"),
        )}
        onClickCapture={(e) => recordUse(e.target)}
        onDragStartCapture={(e) => recordUse(e.target)}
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
                <GroupItem
                  itemKey={RECENT_KEY}
                  name="Recent"
                  icon={<Icon.Time />}
                  count={recent.data.length}
                />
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
            <Button.CreateListItem size="small" onClick={handleCreateGroup}>
              New group
            </Button.CreateListItem>
          )}
        </Flex.Box>
        <Flex.Box y empty grow className={CSS.BE("schematic", "symbols", "main")}>
          {list}
        </Flex.Box>
      </Flex.Box>
    </ChangeContext>
  );
};
