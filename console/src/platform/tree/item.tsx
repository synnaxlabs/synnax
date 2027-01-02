// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/tree/item.css";

import type { color, resource, Synnax } from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import type { color as xcolor } from "@synnaxlabs/x";
import type { FC, ReactElement, ReactNode } from "react";

import { CSS } from "@/platform/css";
import type { Children } from "@/platform/tree/children";
import { MatchGroup, useHighlight } from "@/platform/tree/search";
import type {
  BaseProps,
  ContextMenu,
  EditName,
  Menu,
  Resource,
} from "@/platform/tree/types";

// ItemProps are the props the Tree passes to a resource type's Item. The Item owns its
// own icon and double-click behavior, so neither is threaded through here.
export interface ItemProps extends Omit<Tree.ItemProps<string>, "id" | "resource"> {
  resource: Resource;
  loading: boolean;
}

// ContentProps extend ItemProps with the icon and double-click handler the factory
// resolves. A custom Content receives these; the default row renders them directly.
export interface ContentProps extends ItemProps {
  icon?: Icon.ReactElement;
  onDoubleClick: () => void;
}

export interface Content extends FC<ContentProps> {}

export interface CanDropProps extends Haul.DraggingState {
  /** The root of the tree. */
  root: resource.ID;
  /** The resource the items would drop onto. */
  destination: Resource;
  /** The tree ancestors of the destination, nearest first, ending with the root. */
  ancestors: resource.ID[];
  /** The tree items the drop would move. */
  moved: Dropped[];
}

/** Decides whether a node accepts the dragged items. */
export interface CanDrop {
  (props: CanDropProps): boolean;
}

export interface Dropped {
  id: resource.ID;
  /** The name of the item, as the tree shows it. */
  name: string;
  /** The tree ancestors of the item, nearest first, ending with the tree root. */
  ancestors: resource.ID[];
}

export interface DropProps {
  client: Synnax;
  destination: Resource;
  /** The tree ancestors of the destination that the tree shows, nearest first. */
  ancestors: Resource[];
  items: Dropped[];
}

/** Moves the dropped items into a node. */
export interface Drop {
  (props: DropProps): Promise<void>;
}

/** Returns what a drag of the resource carries besides the resource itself. */
export interface HaulItems {
  (resource: Resource, client: Synnax): Haul.Item[];
}

export interface HaulPreviewProps {
  /** The resource the drag started on. */
  resource: Resource;
  client: Synnax;
  /** How many resources the drag carries. */
  count: number;
  /** Resolves a color reference to its value for the theme. */
  resolveColor: (ref?: color.Ref) => xcolor.Color | undefined;
}

/**
 * Renders the drag preview of a resource. The preview renders outside every provider,
 * so it reads data from the client cache and resolves colors with resolveColor, never
 * through hooks.
 */
export interface HaulPreview {
  (props: HaulPreviewProps): ReactNode;
}

export interface DeleteProps extends Pick<BaseProps, "client" | "store"> {
  keys: string[];
}

/** Deletes resources of one type without a prompt. */
export interface Delete {
  (props: DeleteProps): Promise<void>;
}

export interface ContentsProps extends Pick<BaseProps, "client"> {
  keys: string[];
}

/** Returns the resources inside resources of one type, at any depth. */
export interface Contents {
  (props: ContentsProps): Promise<resource.ID[]>;
}

/**
 * Item renders one resource in the resource tree. The component carries the static
 * behavior of its resource type (children, order, drag, context menu) as properties,
 * which the Tree reads imperatively.
 */
export interface Item extends FC<ItemProps> {
  hasChildren: boolean;
  /** Whether nodes of this type show before the other children of their parent. */
  folder: boolean;
  children?: Children;
  canDrop: CanDrop;
  /**
   * Whether a node of this type takes drops. A drop on any other node goes to its
   * parent.
   */
  droppable: boolean;
  drop?: Drop;
  /** Renders its children with the handler that moves dropped items into the node. */
  OnDrop: FC<OnDropProps>;
  haulItems: HaulItems;
  haulPreview: HaulPreview;
  ContextMenu?: ContextMenu;
  /**
   * Deletes resources of this type without a prompt. A selection of several types
   * offers Delete only when each of its types has one.
   */
  delete?: Delete;
  /** The menu that a surface outside a tree, such as a select, opens on a record. */
  Menu?: Menu;
  /**
   * Returns the resources inside resources of this type. A delete of a resource also
   * deletes its contents first, and keeps the resource when one of them fails.
   */
  contents?: Contents;
  /** A deep link opens a resource of this type. */
  linkable: boolean;
  /** The name of the resource type, such as "Task", when the item gives one. */
  typeName?: string;
  /** Whether a double click on the item opens its resource. */
  selectable: boolean;
  /** Returns the icon that the item shows for the resource. */
  icon: (resource: Resource) => Icon.ReactElement | undefined;
  /** Renders its children with the handler that a double click on the item runs. */
  OnSelect: FC<OnSelectProps>;
  /** Whether the item renames its resource. */
  renameable: boolean;
  /** Renders its children with the handler that renames the resource. */
  OnRename: FC<OnRenameProps>;
}

export interface OnSelectProps {
  children: (onSelect: (resource: Resource) => void) => ReactNode;
}

export interface OnDropProps {
  children: (drop: Drop | undefined) => ReactNode;
}

export interface OnRenameProps {
  /** Edits the name. Defaults to an edit of the name in the tree. */
  editName?: EditName;
  children: (onRename: (resource: Resource) => void) => ReactNode;
}

export interface Items extends Partial<Record<resource.Type, Item>> {}

export interface DefaultContentProps extends ContentProps {
  /** What shows at the end, after the name. */
  children?: ReactNode;
}

/** The line of a node with no content of its own: its icon and its name. */
export const DefaultContent = ({
  onDoubleClick,
  resource,
  icon,
  loading,
  children,
  ...rest
}: DefaultContentProps): ReactElement => {
  const highlight = useHighlight();
  return (
    <Tree.Item {...rest} onDoubleClick={onDoubleClick}>
      {icon}
      <Text.MaybeEditable
        id={List.itemNameID(resource.key)}
        value={resource.name}
        onChange
        allowDoubleClick={false}
        className={CSS.BE("tree-item", "name")}
        overflow="fade"
        highlight={highlight}
      />
      <MatchGroup itemKey={resource.key} />
      {children}
    </Tree.Item>
  );
};

const noop = (): void => {};

export interface CreateItemParams {
  icon?: Icon.ReactElement | ((resource: Resource) => Icon.ReactElement);
  useOnSelect?: () => (resource: Resource) => void;
  /** Returns the handler that renames, in place by default. Cmd+E in a tree runs it. */
  useRename?: (editName?: EditName) => (resource: Resource) => void;
  /** Lists the children of a node of this type. */
  children?: Children;
  /** Whether a node of this type expands. Defaults to whether it lists children. */
  hasChildren?: boolean;
  /** Whether nodes of this type show before the other children of their parent. */
  folder?: boolean;
  canDrop?: CanDrop;
  /** Moves dropped items into a node of this type. Required when canDrop can pass. */
  drop?: Drop;
  /** Returns the drop handler, for a drop that needs a hook, such as a dialog. */
  useDrop?: () => Drop;
  haulItems?: HaulItems;
  /** The name of the resource type, which the default drag preview shows. */
  typeName?: string;
  /** Overrides the default drag preview: the icon, the name, and the type name. */
  haulPreview?: HaulPreview;
  ContextMenu?: ContextMenu;
  /** Deletes resources of this type without a prompt. */
  delete?: Delete;
  /** The menu that a surface outside a tree, such as a select, opens on a record. */
  Menu?: Menu;
  /** Returns the resources inside resources of this type, at any depth. */
  contents?: Contents;
  /** A deep link opens a resource of this type. */
  linkable?: boolean;
  Content?: Content;
}

export const createItem = ({
  icon,
  useOnSelect,
  useRename,
  children,
  hasChildren = children != null,
  folder = false,
  canDrop = () => false,
  drop,
  useDrop,
  haulItems = () => [],
  typeName,
  haulPreview,
  ContextMenu,
  delete: deleteResources,
  Menu,
  contents,
  linkable = false,
  Content: ContentComp,
}: CreateItemParams): Item => {
  const Row = ContentComp ?? DefaultContent;
  const useSelect = useOnSelect ?? (() => noop);
  const useOnRename = useRename ?? (() => noop);
  const resolveIcon = (resource: Resource): Icon.ReactElement | undefined =>
    Icon.resolve(typeof icon === "function" ? icon(resource) : icon);
  const facts = typeName == null ? [] : [typeName];
  const defaultHaulPreview: HaulPreview = ({ resource, count }) => (
    <Haul.Preview
      icon={resolveIcon(resource)}
      name={resource.name}
      facts={facts}
      count={count}
    />
  );
  const Component = (props: ItemProps): ReactElement => {
    const onSelect = useSelect();
    const handleDoubleClick = () => onSelect(props.resource);
    return (
      <Row
        {...props}
        icon={resolveIcon(props.resource)}
        onDoubleClick={handleDoubleClick}
      />
    );
  };
  const OnSelect = ({ children }: OnSelectProps): ReactNode => {
    const onSelect = useSelect();
    return children(onSelect);
  };
  const OnRename = ({ editName, children }: OnRenameProps): ReactNode => {
    const onRename = useOnRename(editName);
    return children(onRename);
  };
  const useItemDrop = useDrop ?? (() => drop);
  const OnDrop = ({ children }: OnDropProps): ReactNode => children(useItemDrop());
  const item = Component as Item;
  item.icon = resolveIcon;
  item.OnSelect = OnSelect;
  item.OnRename = OnRename;
  item.renameable = useRename != null;
  item.hasChildren = hasChildren;
  item.folder = folder;
  item.children = children;
  item.canDrop = canDrop;
  item.droppable = drop != null || useDrop != null;
  item.drop = drop;
  item.OnDrop = OnDrop;
  item.haulItems = haulItems;
  item.haulPreview = haulPreview ?? defaultHaulPreview;
  item.ContextMenu = ContextMenu;
  item.delete = deleteResources;
  item.Menu = Menu;
  item.contents = contents;
  item.linkable = linkable;
  item.typeName = typeName;
  item.selectable = useOnSelect != null;
  return item;
};

// DefaultItem is the fallback used for resource types with no registered Item: an
// unadorned name row with no children and no drag or drop behavior.
export const DefaultItem: Item = createItem({});
