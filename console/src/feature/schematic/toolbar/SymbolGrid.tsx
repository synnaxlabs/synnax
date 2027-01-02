// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DisconnectedError, group, schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Access, Group, Schematic, Synnax } from "@synnaxlabs/pluto";
import { id } from "@synnaxlabs/x";
import {
  createContext,
  type DragEvent,
  type ReactElement,
  type ReactNode,
  use,
} from "react";
import * as z from "zod";

import { Symbol } from "@/feature/schematic/symbol";
import { PreviewBox } from "@/feature/schematic/toolbar/PreviewBox";
import { useCreateGroup } from "@/feature/schematic/toolbar/SymbolGroups";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Export } from "@/platform/export";
import { Modals } from "@/platform/modals";
import { Toolbar } from "@/platform/toolbar";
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

export const ChangeContext = createContext<SymbolsChangeProps | undefined>(undefined);
ChangeContext.displayName = "Symbols.ChangeContext";

const createSymbolParams = (
  ref: schematic.symbol.Ref,
  name?: string,
): Schematic.AddNodeProps<"symbol"> => ({
  key: id.create(),
  name,
  config: {
    variant: "symbol",
    spec: ref,
  },
});

/** A symbol of the toolbar that the Console holds: a built-in or another element. */
export interface StaticItem {
  key: string;
  name: string;
  /** More words that a search finds the symbol by. */
  searchTerms?: string;
}

const createStaticItem = (key: string): StaticItem => {
  const name = Schematic.Node.builtinName(key);
  if (name != null) return { key, name };
  const spec = Schematic.Node.resolveSpec(key);
  return { key, name: spec.name, searchTerms: spec.searchTerms };
};

/** @returns the symbols of the groups, each once. */
export const itemsOf = (groups: Schematic.Node.Group[]): StaticItem[] =>
  [...new Set(groups.flatMap((g) => g.symbols))].map(createStaticItem);

/** STATIC_ITEMS holds the static symbols of every group. */
export const STATIC_ITEMS: StaticItem[] = itemsOf(Schematic.Node.GROUPS);

/** A symbol of the toolbar: a static one, or a custom one of the Core. */
export type SymbolItem = StaticItem | schematic.symbol.Symbol;

/** @returns whether the key of an item is the key of a custom symbol. */
export const isCustom = (key: string): boolean =>
  z.validate(schematic.symbol.keyZ, key);

const SymbolPreview = Schematic.Node.REGISTRY.symbol.Preview;

const createSymbolPreviewConfig = (ref: schematic.symbol.Ref) =>
  Schematic.Node.createConfig({ variant: "symbol", spec: ref });

/**
 * The picture that the pointer drags. It renders above the theme and the client, so it
 * takes its paints in place of reading them through a hook.
 */
const DragPicture = (props: Schematic.Node.Custom.DrawingProps): ReactElement => (
  <Schematic.Node.Primitive.Div orientation="left">
    <Schematic.Node.Custom.Drawing {...props} />
  </Schematic.Node.Primitive.Div>
);

interface CellProps extends List.ItemProps<string> {
  /** The spec of the symbol, when it draws as a symbol node. */
  spec?: schematic.symbol.Spec;
  /** Creates the node that a click adds and a drag hauls. */
  createParams: () => Schematic.AddNodeProps;
  drawing: ReactElement;
  /** The drawing that the pointer drags, at its size on the canvas. */
  dragPicture: ReactElement;
}

/** Cell shows one symbol, which a click adds and a drag places. */
const Cell = ({
  spec,
  createParams,
  drawing,
  dragPicture,
  children,
  ...rest
}: CellProps): ReactElement => {
  const { itemKey } = rest;
  const addNode = Schematic.useAddNode();
  const dispatch = Session.useDispatch();
  const { startDrag, onDragEnd } = Haul.useDrag(HAUL_DRAG_PROPS);
  const change = use(ChangeContext);
  const recordUse = () =>
    dispatch(Session.Schematic.recordSymbolUse({ symbol: itemKey }));
  const handleClick = () => {
    const params = createParams();
    if (change != null) {
      change.onChange(params.config, spec);
      return;
    }
    addNode(params);
    recordUse();
  };
  const handleDragStart = (event: DragEvent<HTMLElement>) =>
    startDrag({
      event,
      items: [Schematic.createHaulItem(createParams())],
      preview: dragPicture,
      anchor: "corner",
      onSuccessfulDrop: recordUse,
    });
  return (
    <Toolbar.PaletteItem
      className={CSS.BE("schematic-symbols", "button")}
      draggable={change == null}
      selected={change?.value === itemKey}
      onDragStart={handleDragStart}
      onDragEnd={onDragEnd}
      onClick={handleClick}
      {...rest}
    >
      <PreviewBox>{drawing}</PreviewBox>
      {children}
    </Toolbar.PaletteItem>
  );
};

const StaticCell = (props: List.ItemProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const variant = itemKey as Schematic.Node.Variant;
  const item = List.useItem<string, StaticItem>(itemKey);
  const builtin = Schematic.Node.BUILTINS.get(itemKey);
  const paints = Schematic.Node.Custom.usePaints(
    builtin,
    Schematic.Node.Custom.NO_READINGS,
    { builtin: true },
  );
  if (item == null) return null;
  const ref: schematic.symbol.Ref = { type: "builtin", name: itemKey };
  let drawing: ReactElement;
  let dragPicture: ReactElement;
  if (builtin != null) {
    const config = createSymbolPreviewConfig(ref);
    drawing = <SymbolPreview {...config} />;
    // A valve draws in the box its node keeps, so the drop puts it where the picture
    // shows it.
    dragPicture = Schematic.Node.isJunction(config) ? (
      <SymbolPreview {...config} scale={1} />
    ) : (
      <DragPicture
        spec={builtin}
        paints={paints}
        builtin
        frame={Schematic.Node.definitionOf(ref)?.frame}
      />
    );
  } else {
    const { Preview } = Schematic.Node.resolveSpec(variant);
    const config = Schematic.Node.createConfig({ variant });
    drawing = <Preview {...config} />;
    dragPicture = <Preview {...config} scale={1} />;
  }
  return (
    <Cell
      spec={builtin}
      createParams={() =>
        builtin != null
          ? createSymbolParams(ref)
          : { key: id.create(), config: { variant } }
      }
      drawing={drawing}
      dragPicture={dragPicture}
      {...props}
    >
      <Text.Text level="small" lineClamp={2}>
        {item.name}
      </Text.Text>
    </Cell>
  );
};

const CustomCell = (props: List.ItemProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const symbol = List.useItem<string, schematic.symbol.Symbol>(itemKey);
  const paints = Schematic.Node.Custom.usePaints(
    symbol?.data,
    Schematic.Node.Custom.NO_READINGS,
  );
  const { update: rename } = Schematic.Symbol.useRename();
  const canRename = Access.useUpdateGranted(schematic.symbol.resourceID(itemKey));
  const handleRename = (name: string) => rename({ key: itemKey, name });
  if (symbol == null) return null;
  const ref: schematic.symbol.Ref = { type: "custom", key: itemKey };
  return (
    <Cell
      spec={symbol.data}
      createParams={() => createSymbolParams(ref, symbol.name)}
      drawing={<SymbolPreview {...createSymbolPreviewConfig(ref)} />}
      dragPicture={<DragPicture spec={symbol.data} paints={paints} />}
      {...props}
    >
      <Text.MaybeEditable
        id={List.itemNameID(itemKey)}
        level="small"
        value={symbol.name}
        allowDoubleClick={false}
        lineClamp={2}
        onChange={canRename ? handleRename : undefined}
      />
    </Cell>
  );
};

const SymbolCell = (props: List.ItemProps<string>): ReactElement =>
  isCustom(props.itemKey) ? <CustomCell {...props} /> : <StaticCell {...props} />;

/** symbolCell renders the cell of a static or a custom symbol. */
export const symbolCell = Component.renderProp(SymbolCell);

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
    const copy = await client.schematics.symbols.create(
      { name: `${name} (copy)`, group: key, data: spec },
      { renameIfTaken: true },
    );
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
              textValue={g.name}
              onClick={() => handleDuplicate(g.key)}
            >
              <Icon.Group />
              <Text.Text overflow="fade">{g.name}</Text.Text>
            </Menu.Item>
          ))}
          {canCreateGroup && (
            <Menu.Item itemKey="newGroup" onClick={() => handleDuplicate()}>
              <Icon.Add />
              Create folder…
            </Menu.Item>
          )}
        </Menu.Menu>
      </Menu.Dialog>
    </Menu.Sub>
  );
};

interface SymbolMenuProps {
  itemKey: string;
}

interface StaticSymbolMenuProps extends SymbolMenuProps {
  onSelectGroup: (group: group.Key) => void;
}

const StaticSymbolMenu = ({
  itemKey,
  onSelectGroup,
}: StaticSymbolMenuProps): ReactElement => {
  const item = List.useItem<string, StaticItem>(itemKey);
  const spec = Schematic.Node.BUILTINS.get(itemKey);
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

const CustomSymbolMenu = ({ itemKey }: SymbolMenuProps): ReactElement => {
  const item = List.useItem<schematic.symbol.Key, schematic.symbol.Symbol>(itemKey);
  const canRename = Access.useUpdateGranted(schematic.symbol.resourceID(itemKey));
  const canDelete = Access.useDeleteGranted(schematic.symbol.resourceID(itemKey));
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
    openEdit({ symbolKey: itemKey });
  };
  return (
    <ContextMenu.Menu>
      <Menu.Item itemKey="edit" onClick={handleEdit}>
        <Icon.Edit />
        Edit
      </Menu.Item>
      {canRename && (
        <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(itemKey))} />
      )}
      <Menu.Divider />
      <Export.ContextMenuItem
        onClick={() => exportSymbol(schematic.symbol.resourceID(itemKey))}
      />
      <Menu.Divider />
      {canDelete && <ContextMenu.DeleteItem onClick={() => del.update(itemKey)} />}
      <Menu.Divider />
      <ContextMenu.ReloadConsoleItem />
    </ContextMenu.Menu>
  );
};

export interface SymbolGridProps extends Omit<
  List.FrameProps<string, SymbolItem>,
  "children"
> {
  /** Shows in place of the cells when the grid has none. */
  emptyContent?: ReactNode;
  /** Opens the group that a copy of a symbol goes to. */
  onSelectGroup: (group: group.Key) => void;
  /** Renders one cell. Defaults to {@link symbolCell}. */
  cell?: List.ItemRenderProp<string>;
}

/** SymbolGrid shows the symbols of a list as cells, with the menu of each symbol. */
export const SymbolGrid = ({
  emptyContent,
  onSelectGroup,
  cell = symbolCell,
  ...rest
}: SymbolGridProps): ReactElement => {
  const menuProps = Menu.useContextMenu();
  return (
    <List.Frame<string, SymbolItem> {...rest}>
      <Menu.ContextMenu
        {...menuProps}
        menu={({ keys: [itemKey] }) =>
          isCustom(itemKey) ? (
            <CustomSymbolMenu itemKey={itemKey} />
          ) : (
            <StaticSymbolMenu itemKey={itemKey} onSelectGroup={onSelectGroup} />
          )
        }
      >
        <Toolbar.PaletteList onContextMenu={menuProps.open}>
          <List.Items emptyContent={emptyContent}>{cell}</List.Items>
        </Toolbar.PaletteList>
      </Menu.ContextMenu>
    </List.Frame>
  );
};
