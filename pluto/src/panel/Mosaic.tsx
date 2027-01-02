// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/panel/Mosaic.css";

import { panel, query } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import type { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Portal } from "@synnaxlabs/lyra/portal";
import { Select } from "@synnaxlabs/lyra/select";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { type direction, type location, xy } from "@synnaxlabs/x";
import {
  type DragEvent,
  type DragEventHandler,
  memo,
  type ReactElement,
  type ReactNode,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { Errors } from "@/errors";
import { Mosaic as Base } from "@/mosaic";
import { createTabDragPayload, parseTabDragPayload } from "@/panel/haul";
import {
  landedTabKey,
  useCanEdit,
  useLeafNode,
  useMoveTabToPanel,
  useNodeVariant,
  useRoot,
  useSingleDispatch,
  useSplitNode,
  useTabKeys,
} from "@/panel/queries";
import { Scope, TabScope } from "@/panel/scope";
import { Synnax } from "@/synnax";

/** A flash of one tab of a {@link Mosaic}. */
export interface MosaicFlash {
  tabKey: panel.TabKey;
  /** A new count starts the flash again, even while the last one still shows. */
  count: number;
}

export interface MosaicProps extends Omit<
  Base.FrameProps,
  "onDrop" | "onCreate" | "onResize" | "onSelect" | "children" | "contextMenu"
> {
  selected?: panel.TabKey[];
  onSelect?: (tabKey: panel.TabKey) => void;
  children: Component.RenderProp<{}>;
  tabName?: Component.RenderProp<{}>;
  onCreateTab?: () => panel.NewTab | undefined;
  /**
   * Resolves the key of a dropped tab-create item to the tab it opens. A promise defers
   * the open until it settles. A throw or a rejection refuses the drop and shows why.
   */
  resolveDroppedTab?: (
    key: string,
  ) => panel.NewTab | undefined | Promise<panel.NewTab | undefined>;
  /** Renders the full tab context menu. When a tab is under the cursor, the
   * render prop runs inside that tab's scope, so {@link CloseTabMenuItem} and
   * {@link SplitTabMenuItems} can be composed with caller items in any order. */
  contextMenu?: Component.RenderProp<Menu.ContextMenuMenuProps>;
  /** Rendered in a leaf's content area when the leaf has no tabs. */
  emptyContent?: ReactNode;
  /** Tab the mosaic collapses to: the frame renders a single leaf holding this
   * tab in place of the tree. Content stays mounted through the portal layer;
   * background tabs detach from the DOM, so their canvas draws stop. */
  overlaid?: panel.TabKey;
  /** Called when the user requests to exit the overlaid state. */
  onStopOverlay?: () => void;
  /** The tab that flashes once, together with the leaf that shows it. */
  flashing?: MosaicFlash;
  /** Called when the flash ends. */
  onFlashEnd?: () => void;
  /**
   * The tab that shows the look of a flash, together with the leaf when the leaf shows
   * it, until this changes. It never moves the layout or scrolls the tab into view.
   */
  marked?: panel.TabKey;
  /** Called in place of onSelect when a drop opens the tab that already has the
   * focus, so nothing else shows that the drop worked. */
  onReopen?: (tabKey: panel.TabKey) => void;
}

interface FlashContextValue extends Pick<
  MosaicProps,
  "flashing" | "onFlashEnd" | "marked"
> {}

const [FlashContext, useFlash] = context.create<FlashContextValue>({
  defaultValue: {},
  displayName: "Panel.Mosaic.FlashContext",
});

const scrollIntoView = (el: HTMLElement | null): void =>
  el?.scrollIntoView({ block: "nearest", inline: "nearest" });

interface FlashProps {
  /** The tab whose flash this shows, absent in a leaf with no tabs. */
  tabKey?: panel.TabKey;
  part: "tab" | "leaf";
}

/**
 * One half of a flash, laid over the tab or the leaf that renders it. Split from both
 * so that a flash re-renders neither. Both halves last the same time, so the tab alone
 * reports the end. A marked tab holds the same look, and a flash shows over it.
 */
const Flash = ({ tabKey, part }: FlashProps): ReactElement | null => {
  const { flashing, onFlashEnd, marked } = useFlash();
  if (tabKey == null) return null;
  const held = marked === tabKey;
  const flash = flashing != null && flashing.tabKey === tabKey;
  if (!held && !flash) return null;
  const className = CSS.cls(
    CSS.BE("panel-mosaic", "flash"),
    CSS.BEM("panel-mosaic", "flash", part),
  );
  return (
    <>
      {held && (
        <span
          className={CSS.cls(className, CSS.BEM("panel-mosaic", "flash", "held"))}
        />
      )}
      {flash && (
        <span
          key={flashing.count}
          ref={part === "tab" ? scrollIntoView : undefined}
          className={className}
          onAnimationEnd={part === "tab" ? onFlashEnd : undefined}
        />
      )}
    </>
  );
};
Flash.displayName = "Panel.Mosaic.Flash";

interface TabProps extends Pick<MosaicProps, "tabName"> {
  tabKey: panel.TabKey;
  onClose: (tabKey: panel.TabKey) => void;
  canEdit: boolean;
}

const Tab = ({ tabKey, tabName, onClose, canEdit }: TabProps): ReactElement => {
  const { startDrag, onDragEnd } = Base.useDragTab();
  const key = Scope.use();
  const client = Synnax.use();
  const handleDragStart: DragEventHandler<HTMLDivElement> = (e) => {
    const cached = client?.panels.watch(key).getCached();
    if (!query.isLive(cached)) return;
    const tab = panel.findTab(cached.root, tabKey);
    if (tab == null) return;
    startDrag(e, tabKey, createTabDragPayload(key, tab));
  };
  const handleClose = () => onClose(tabKey);
  return (
    <Tabs.Tab
      key={tabKey}
      itemKey={tabKey}
      draggable={canEdit}
      onDragStart={handleDragStart}
      onDragEnd={onDragEnd}
      // Tabs.Tab binds Delete to onClose, so withholding it also closes that route.
      onClose={canEdit ? handleClose : undefined}
    >
      <TabScope.Provider value={tabKey}>{tabName?.({})}</TabScope.Provider>
      {canEdit && <Tabs.Close onClick={handleClose} />}
      <Flash tabKey={tabKey} part="tab" />
    </Tabs.Tab>
  );
};

interface NodeProps
  extends
    Pick<Base.LeafProps, "nodeKey">,
    Pick<TabProps, "tabName" | "onClose" | "canEdit"> {
  onAdd: (nodeKey: number) => void;
  onContextMenu: Menu.ContextMenuOpen;
  emptyContent?: ReactNode;
}

/**
 * The command that creates a tab. The embedding app binds and provides it, and the
 * create button shows its keys.
 */
export const CREATE_TAB_COMMAND = "panel_create_tab";

const CREATE_TAB_TOOLTIP = <Shortcut.Text command={CREATE_TAB_COMMAND} level="small" />;

const EXIT_FOCUS_TOOLTIP = (
  <Shortcut.Text command={Shortcut.CANCEL_COMMAND} level="small" />
);

interface CreateTabProps {
  /** The key of the leaf that holds the button. */
  nodeKey: number;
  /** The leaf's own selected tab, absent when the leaf holds none. */
  selected?: panel.TabKey;
  onAdd: () => void;
}

/**
 * The button that adds a tab to a leaf. Split from the leaf so the subscription to the
 * selection head re-renders the button alone: focus moving between leaves must not
 * re-render either leaf's tabs.
 */
const CreateTab = ({ nodeKey, selected, onAdd }: CreateTabProps): ReactElement => {
  // Create acts on the panel's focused tab, so only the leaf holding that tab may
  // advertise the shortcut. An empty leaf holds none, and "" matches no tab.
  const { head } = Select.useItemState(selected ?? "");
  const bound = Shortcut.useContext().bindings(CREATE_TAB_COMMAND).length > 0;
  const dropProps = Base.useCreateDropTarget({ nodeKey });
  return (
    <Button.Button
      {...dropProps}
      variant="text"
      size="small"
      onClick={onAdd}
      className={CSS.BE("panel-mosaic", "create")}
      tooltip={head && bound ? CREATE_TAB_TOOLTIP : undefined}
    >
      <Icon.Add color={9} />
    </Button.Button>
  );
};
CreateTab.displayName = "Panel.Mosaic.CreateTab";

const Leaf = memo(
  ({
    nodeKey,
    onAdd,
    onContextMenu,
    emptyContent,
    canEdit,
    ...rest
  }: NodeProps): ReactElement => {
    const { tabs } = useLeafNode({ nodeKey });
    const selected = Select.useSelectedAmong(tabs) ?? tabs[0];
    const { onSelect } = Select.useContext();
    const handleAdd = () => onAdd(nodeKey);
    const handleSelectContent = () => onSelect(selected);
    const selectorDropProps = Base.useSelectorDropProps({ nodeKey, tabKeys: tabs });
    return (
      <Base.Leaf nodeKey={nodeKey} grow>
        <Tabs.Frame grow>
          <Tabs.Selector
            align="start"
            {...selectorDropProps}
            onContextMenu={onContextMenu}
          >
            {tabs.map((tabKey) => (
              <Tab key={tabKey} tabKey={tabKey} canEdit={canEdit} {...rest} />
            ))}
            {canEdit && (
              <Flex.Box
                align="center"
                justify="center"
                className={CSS.BE("panel-mosaic", "cap")}
              >
                <CreateTab nodeKey={nodeKey} selected={selected} onAdd={handleAdd} />
              </Flex.Box>
            )}
          </Tabs.Selector>
          <Tabs.Content grow>
            {selected != null ? (
              <Portal.Out
                itemKey={selected}
                className={CSS.BE("panel-mosaic", "portal-out")}
                onClickCapture={handleSelectContent}
              />
            ) : (
              emptyContent
            )}
            <Base.Shield />
          </Tabs.Content>
          <Flash tabKey={selected} part="leaf" />
        </Tabs.Frame>
      </Base.Leaf>
    );
  },
);
Leaf.displayName = "Panel.Mosaic.Leaf";

const Split = memo(({ nodeKey, ...rest }: NodeProps): ReactElement => {
  const { direction, size } = useSplitNode({ nodeKey });
  return (
    <Base.Split nodeKey={nodeKey} direction={direction} size={size}>
      <Node nodeKey={panel.childNodeKey(nodeKey, "first")} {...rest} />
      <Node nodeKey={panel.childNodeKey(nodeKey, "last")} {...rest} />
    </Base.Split>
  );
});
Split.displayName = "Panel.Mosaic.Split";

const Node = memo(({ nodeKey, ...rest }: NodeProps): ReactElement => {
  const C = useNodeVariant({ nodeKey }) == "split" ? Split : Leaf;
  return <C nodeKey={nodeKey} {...rest} />;
});
Node.displayName = "Panel.Mosaic.Node";

interface OverlaidLeafProps extends Pick<TabProps, "tabName" | "onClose" | "canEdit"> {
  overlaid: panel.TabKey;
  onStopOverlay?: () => void;
  onContextMenu: Menu.ContextMenuOpen;
}

const OverlaidLeaf = ({
  overlaid,
  onStopOverlay,
  onContextMenu,
  ...rest
}: OverlaidLeafProps): ReactElement => (
  <Tabs.Frame grow className={CSS.BE("panel-mosaic", "overlaid-leaf")}>
    <Tabs.Selector align="start" onContextMenu={onContextMenu}>
      <Tab tabKey={overlaid} {...rest} />
      <Button.Button
        variant="text"
        size="small"
        onClick={onStopOverlay}
        className={CSS.BE("panel-mosaic", "overlaid-exit")}
        tooltip={EXIT_FOCUS_TOOLTIP}
      >
        <Icon.Collapse />
        Exit focus
      </Button.Button>
    </Tabs.Selector>
    <Tabs.Content grow>
      <Portal.Out itemKey={overlaid} className={CSS.BE("panel-mosaic", "portal-out")} />
    </Tabs.Content>
    <Flash tabKey={overlaid} part="leaf" />
  </Tabs.Frame>
);

/** Props for {@link CloseTabMenuItem}. */
export interface CloseTabMenuItemProps {
  /** The command whose keys the item shows. The app binds the close key and chooses
   * the tab it acts on, so only the app knows whether this tab is that tab. */
  shortcut?: string;
}

/** CloseTabMenuItem closes the context menu's tab. Hidden from a viewer who cannot
 * write the panel. Must render inside the tab context menu passed to {@link Mosaic}. */
export const CloseTabMenuItem = ({
  shortcut,
}: CloseTabMenuItemProps = {}): ReactElement | null => {
  const tabKey = TabScope.use();
  const dispatch = useSingleDispatch();
  const canEdit = useCanEdit({});
  const handleClose = () => dispatch(panel.removeTab({ key: tabKey }));
  if (!canEdit) return null;
  return (
    <Menu.Item itemKey="close" onClick={handleClose} shortcut={shortcut}>
      <Icon.Close />
      Close
    </Menu.Item>
  );
};

/** SplitTabMenuItems splits the context menu's tab horizontally or vertically.
 * Hidden when the tab cannot be split, or from a viewer who cannot write the panel.
 * Must render inside the tab context menu passed to {@link Mosaic}. */
export const SplitTabMenuItems = (): ReactElement | null => {
  const tabKey = TabScope.use();
  const dispatch = useSingleDispatch();
  const root = useRoot({});
  const canEdit = useCanEdit({});
  const handleSplit = (direction: direction.Direction) =>
    dispatch(panel.splitTab({ key: tabKey, direction }));
  if (!canEdit || !panel.canSplitTab(root, tabKey)) return null;
  return (
    <>
      <Menu.Item itemKey="splitX" onClick={() => handleSplit("x")}>
        <Icon.SplitX />
        Split horizontally
      </Menu.Item>
      <Menu.Item itemKey="splitY" onClick={() => handleSplit("y")}>
        <Icon.SplitY />
        Split vertically
      </Menu.Item>
    </>
  );
};

const EMPTY_SELECTED: panel.TabKey[] = [];

/**
 * Opens the dropped tab-create items at the location of the drop in the tab whose
 * content took it.
 */
type ContentCreate = (
  tabKey: panel.TabKey,
  tabKeys: string[],
  location: location.Location,
) => void;

const filterYielding = (items: Haul.Item[]): Base.TabCreateHaulItem[] =>
  Base.filterTabCreateHaulItems(items).filter(({ data }) => data?.yielding === true);

interface ContentDropProps {
  tabKey: panel.TabKey;
  onCreate: ContentCreate;
  disabled: boolean;
  children: ReactNode;
}

// The shield stays down for a yielding drag, and content renders through a portal, so
// its drag events never bubble to the leaf. This target takes the drop that no target
// in the content took. It refuses a drag from its own content, so a row dropped back on
// its list opens nothing.
const ContentDrop = ({
  tabKey,
  onCreate,
  disabled,
  children,
}: ContentDropProps): ReactElement => {
  const [mask, setMask] = useState<location.Location | null>(null);
  const claimed = useRef(false);
  const lastCursor = useRef<xy.XY | null>(null);
  const locationOf = (event: DragEvent): location.Location =>
    Base.dropLocation(
      event.currentTarget as HTMLElement,
      xy.construct(event.clientX, event.clientY),
    );
  const draggingRef = Haul.useDraggingRef();
  const [isSource, setIsSource] = useState(false);
  Haul.useOnResolve(() => setIsSource(false));
  const dropProps = Haul.useDropTarget({
    type: "Panel.Mosaic.Content",
    key: tabKey,
    canDrop: ({ items }) => !disabled && !isSource && filterYielding(items).length > 0,
    onDragOver: ({ event }) => {
      claimed.current = true;
      if (event != null) setMask(locationOf(event));
    },
    onDrop: ({ items, event }) => {
      const created = filterYielding(items);
      onCreate(
        tabKey,
        created.map(({ key }) => key),
        event == null ? "center" : locationOf(event),
      );
      return created;
    },
  });
  // Haul skips a dragover at an unchanged cursor. A dragover at a new cursor that this
  // target did not claim went to a target in the content, so the mask hides.
  const handleDragOver = (event: DragEvent): void => {
    const cursor = xy.construct(event.screenX, event.screenY);
    const moved = lastCursor.current == null || !xy.equals(cursor, lastCursor.current);
    lastCursor.current = cursor;
    claimed.current = false;
    dropProps.onDragOver(event);
    if (moved && !claimed.current) setMask(null);
  };
  return (
    <div
      className={CSS.BE("panel-mosaic", "content-drop")}
      {...dropProps}
      onDragOver={handleDragOver}
      // A native drag, such as one of selected text, hauls nothing and never resolves.
      onDragStart={() => setIsSource(draggingRef.current.items.length > 0)}
    >
      {children}
      {dropProps["data-drag-over"] === true && mask != null && (
        <div
          className={CSS.cls(CSS.BE("mosaic", "mask"), CSS.BEM("mosaic", "mask", mask))}
          data-drop-location={mask}
        />
      )}
    </div>
  );
};

interface PortalInProps
  extends
    Pick<Portal.InProps, "itemKey">,
    Pick<MosaicProps, "children">,
    Pick<ContentDropProps, "onCreate" | "disabled"> {}

const PortalIn = memo(
  ({ itemKey, children, onCreate, disabled }: PortalInProps): ReactElement => (
    <Portal.In itemKey={itemKey}>
      <ContentDrop tabKey={itemKey} onCreate={onCreate} disabled={disabled}>
        <Errors.Boundary>
          <TabScope.Provider value={itemKey}>{children({})}</TabScope.Provider>
        </Errors.Boundary>
      </ContentDrop>
    </Portal.In>
  ),
);
PortalIn.displayName = "Panel.Mosaic.PortalIn";

interface PortaledContentsProps
  extends
    Pick<MosaicProps, "children">,
    Pick<ContentDropProps, "onCreate" | "disabled"> {}

// Content renders into portaled elements hosted from each leaf, so moving a tab around
// the mosaic does not remount it: the destination leaf's Out re-parents the same
// element, preserving DOM state and expensive resources like WebGL contexts.
const PortaledContents = ({
  children,
  onCreate,
  disabled,
}: PortaledContentsProps): ReactElement => {
  const keys = useTabKeys();
  return (
    <>
      {keys.map((key) => (
        <PortalIn key={key} itemKey={key} onCreate={onCreate} disabled={disabled}>
          {children}
        </PortalIn>
      ))}
    </>
  );
};
PortaledContents.displayName = "Panel.Mosaic.PortaledContents";

export const Mosaic = ({
  selected = EMPTY_SELECTED,
  onSelect,
  children,
  tabName,
  onCreateTab,
  resolveDroppedTab,
  contextMenu,
  emptyContent,
  overlaid,
  onStopOverlay,
  flashing,
  onFlashEnd,
  marked,
  onReopen,
  className,
  ...rest
}: MosaicProps): ReactElement | null => {
  const dispatch = useSingleDispatch();
  const key = Scope.use();
  const client = Synnax.use();
  const canEdit = useCanEdit({});

  const moveToPanel = useMoveTabToPanel();
  const handleError = Status.useErrorHandler();

  // The document keeps one tab per resource, so what a drop opens can land on the tab
  // that already has the focus.
  const handleLanded = (tabKey: panel.TabKey) => {
    if (tabKey === selected[0]) onReopen?.(tabKey);
    else onSelect?.(tabKey);
  };

  const handleDrop = ({ nodeKey, tabKey, location, index, data }: Base.OnDropProps) => {
    const source = parseTabDragPayload(data);
    if (source == null || source.panel === key) {
      dispatch(panel.moveTab({ key: tabKey, targetLeaf: nodeKey, index, location }));
      // Another client can close the tab mid-drag, leaving the move a no-op and
      // the key naming a tab this panel no longer holds.
      const cached = client?.panels.watch(key).getCached();
      if (query.isLive(cached) && panel.findTab(cached.root, tabKey) != null)
        onSelect?.(tabKey);
      return;
    }
    handleError(async () => {
      const landed = await moveToPanel({
        source: source.panel,
        destination: key,
        tab: source.tab,
        targetLeaf: nodeKey,
        index,
        location,
      });
      if (landed != null) handleLanded(landed);
    }, "Failed to move tab");
  };

  const handleResize = (split: number, size: number) =>
    dispatch(panel.resizeSplit({ split, size }));

  const handleClose = (key: string) => dispatch(panel.removeTab({ key }));

  // The insert skips a tab whose resource is already open, so the last tab that landed
  // is read back from the document.
  const insertAndSelect = (payload: Parameters<typeof panel.insertTabs>[0]) => {
    const action = panel.insertTabs(payload);
    dispatch(action);
    if (action.type !== "insert_tabs") return;
    const cached = client?.panels.watch(key).getCached();
    if (!query.isLive(cached)) return;
    const landed = action.insertTabs.tabs
      .map((tab) => landedTabKey(cached.root, tab))
      .filter((tabKey) => tabKey != null)
      .at(-1);
    if (landed != null) handleLanded(landed);
  };

  const handleAdd = (path: number) => {
    const tab = onCreateTab?.();
    if (tab == null) return;
    insertAndSelect({ tabs: [tab], targetLeaf: path });
  };

  const insertDropped = (
    tabKeys: string[],
    placement: Omit<Parameters<typeof panel.insertTabs>[0], "tabs">,
  ) =>
    handleError(async () => {
      const resolved = await Promise.all(
        tabKeys.map(async (tabKey) => await resolveDroppedTab?.(tabKey)),
      );
      const tabs = resolved.filter((tab): tab is panel.NewTab => tab != null);
      if (tabs.length === 0) return;
      insertAndSelect({ tabs, ...placement });
    }, "Failed to open tab");

  const handleCreate = ({ nodeKey, location, tabKeys, index }: Base.OnCreateProps) =>
    insertDropped(tabKeys, { targetLeaf: nodeKey, location, index });

  const contentCreateRef = useSyncedRef<ContentCreate>((tabKey, tabKeys, location) =>
    insertDropped(tabKeys, { targetTab: tabKey, location }),
  );
  // Reads through the ref, so the memoized portals do not render again on each render.
  const handleContentCreate: ContentCreate = (tabKey, tabKeys, location) =>
    contentCreateRef.current(tabKey, tabKeys, location);

  const menuProps = Menu.useContextMenu();
  const renderMenu: Component.RenderProp<Menu.ContextMenuMenuProps> = (props) => {
    const tabKey: panel.TabKey | undefined = props.keys[0];
    const content = <Menu.Menu gap="small">{contextMenu?.(props)}</Menu.Menu>;
    if (tabKey == null) return content;
    return <TabScope.Provider value={tabKey}>{content}</TabScope.Provider>;
  };

  return (
    <Portal.Context>
      <PortaledContents onCreate={handleContentCreate} disabled={!canEdit}>
        {children}
      </PortaledContents>
      <Select.Context value={selected} onSelect={onSelect} reselectNoop>
        <Menu.ContextMenu menu={renderMenu} {...menuProps}>
          <Base.Frame
            onDrop={handleDrop}
            onCreate={handleCreate}
            onResize={handleResize}
            disabled={!canEdit}
            className={CSS.cls(
              className,
              overlaid != null && CSS.BM("panel-mosaic", "overlaid"),
            )}
            {...rest}
          >
            <FlashContext value={{ flashing, onFlashEnd, marked }}>
              {overlaid == null ? (
                <Node
                  nodeKey={panel.ROOT_NODE_KEY}
                  onClose={handleClose}
                  onAdd={handleAdd}
                  onContextMenu={menuProps.open}
                  tabName={tabName}
                  emptyContent={emptyContent}
                  canEdit={canEdit}
                />
              ) : (
                <OverlaidLeaf
                  overlaid={overlaid}
                  tabName={tabName}
                  onClose={handleClose}
                  onStopOverlay={onStopOverlay}
                  onContextMenu={menuProps.open}
                  canEdit={canEdit}
                />
              )}
            </FlashContext>
          </Base.Frame>
        </Menu.ContextMenu>
      </Select.Context>
    </Portal.Context>
  );
};
