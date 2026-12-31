// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/collection/Table.css";

import type { status } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Input } from "@synnaxlabs/lyra/input";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import type { record } from "@synnaxlabs/x";
import {
  createContext,
  Fragment,
  type KeyboardEvent,
  type MouseEvent,
  type PointerEvent,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  use,
  useEffect,
  useRef,
  useState,
} from "react";

import { CSS } from "@/platform/css";
import { Page } from "@/platform/page";

/** The items of a {@link Table}, from a Flux list or a static list. */
export interface TableData<
  K extends record.Key,
  E extends record.Keyed<K>,
> extends Pick<Select.FrameProps<K, E>, "getItem" | "subscribe"> {
  data: K[];
  search: (term: string) => void;
  more?: () => void;
  /** False until the first answer, so the empty text does not flash while loading. */
  answered?: boolean;
  /** The status of the list query. An error shows in place of the items. */
  status?: status.Status;
}

/** What the create item of a {@link Table} uses to finish. */
export interface CreateContextValue {
  /** Closes the create item. */
  close: () => void;
  /**
   * Lists the item with the key first from the moment the list holds it. Call it
   * before a save that lists the item before the Core answers.
   */
  creating: (key: record.Key) => void;
  /** Lists a new item under the create item, which then starts empty for the next. */
  created: (key: record.Key) => void;
}

const CreateContext = createContext<CreateContextValue | null>(null);
CreateContext.displayName = "Collection.Create";

/** Returns the callbacks of the create item. Throws outside a create item. */
export const useCreate = (): CreateContextValue => {
  const ctx = use(CreateContext);
  if (ctx == null) throw new Error("Collection.useCreate must be inside a create item");
  return ctx;
};

export interface CreateProviderProps extends CreateContextValue, PropsWithChildren {}

/**
 * Gives its children the callbacks of a create item, for a create item that a page
 * draws in its list instead of at the top of the {@link Table}.
 */
export const CreateProvider = ({
  close,
  creating,
  created,
  children,
}: CreateProviderProps): ReactElement => (
  <CreateContext value={{ close, creating, created }}>{children}</CreateContext>
);

export interface TableProps<K extends record.Key, E extends record.Keyed<K>> {
  list: TableData<K, E>;
  columns: List.Column[];
  /** The plural name of the items, such as "labels". */
  noun: string;
  menu: Menu.ContextMenuProps["menu"];
  /** The create button's text, such as "Create label". Omit when the user cannot. */
  createLabel?: string;
  /**
   * An item that creates in place, used when every field it takes is a column. It
   * finishes through {@link useCreate}. Without it, the create button calls `onCreate`.
   */
  create?: ReactNode;
  /** Opens a modal that creates an item, and resolves with its key or null. */
  onCreate?: () => Promise<K | null> | void;
  /** An item to select and scroll to once the list holds it. */
  selected?: K;
  /** Called once the list shows the item in `selected`. */
  onShowSelected?: () => void;
  children: List.ItemsProps<K>["children"];
}

interface ScrollToProps<K extends record.Key> {
  data: K[];
  itemKey?: K;
  onShow?: () => void;
}

const ScrollTo = <K extends record.Key>({
  data,
  itemKey,
  onShow,
}: ScrollToProps<K>): null => {
  const { scrollToIndex } = List.useScroller<K>();
  const index = itemKey == null ? -1 : data.indexOf(itemKey);
  useEffect(() => {
    if (index === -1) return;
    scrollToIndex(index);
    onShow?.();
  }, [itemKey, index !== -1]);
  return null;
};

const FreshContext = createContext<ReadonlySet<record.Key>>(new Set());
FreshContext.displayName = "Collection.Fresh";

/** Returns the class of an item in a {@link Table}. An item created in it fades in. */
export const useItemClass = (key: record.Key): string =>
  CSS.cls(
    CSS.BE("collection-table", "item"),
    use(FreshContext).has(key) && CSS.BE("collection-table", "fresh"),
  );

const MenuContext = createContext<Pick<
  Menu.UseContextMenuReturn,
  "open" | "target"
> | null>(null);
MenuContext.displayName = "Collection.Menu";

/** The last column of a {@link Table} whose items show a {@link MenuButton}. */
export const MENU_COLUMN: List.Column = { width: "4rem" };

export interface MenuButtonProps {
  /** The name of the item, which tells the buttons of a list apart. */
  name: string;
}

/**
 * Opens the context menu of its item in a {@link Table}, for a user with no right click
 * and for the keyboard. Throws outside a table.
 */
export const MenuButton = ({ name }: MenuButtonProps): ReactElement => {
  const menu = use(MenuContext);
  if (menu == null)
    throw new Error("Collection.MenuButton must be inside a Collection.Table");
  const { open, target } = menu;
  // A press outside the menu closes it before the click, so the press reads whether the
  // click must leave it closed.
  const pressedOpenRef = useRef(false);
  const handlePointerDown = (e: PointerEvent<HTMLElement>): void => {
    pressedOpenRef.current = target?.contains(e.currentTarget) ?? false;
  };
  const handleClick = (e: MouseEvent<HTMLElement>): void => {
    // A click from the keyboard has no detail, and no press comes before it.
    if (e.detail > 0 && pressedOpenRef.current) return;
    // The Enter key sends a click with no position, so the menu opens at the button.
    const { left, bottom } = e.currentTarget.getBoundingClientRect();
    open({
      clientX: left,
      clientY: bottom,
      target: e.currentTarget,
      preventDefault: () => e.preventDefault(),
      stopPropagation: () => e.stopPropagation(),
    });
  };
  return (
    <Button.Button
      variant="text"
      size="small"
      textColor={9}
      tooltip="More"
      aria-label={`More actions for ${name}`}
      aria-haspopup="menu"
      onPointerDown={handlePointerDown}
      onClick={handleClick}
    >
      <Icon.KebabMenu />
    </Button.Button>
  );
};

/**
 * The columns of a new item. An error under a field grows the item down, and each
 * control keeps its line.
 */
export const CreateCells = ({ children }: PropsWithChildren): ReactElement => (
  <List.Cells className={CSS.BE("collection-table", "create-cells")}>
    {children}
  </List.Cells>
);

/** Lays out the fields of a new item on the columns of its {@link Table}. */
export const CreateFrame = ({ children }: PropsWithChildren): ReactElement => (
  // Live, so a screen reader speaks an error when it shows under a field.
  <div className={CSS.BE("collection-table", "create")} aria-live="polite">
    <span className={CSS.BE("collection-table", "create-check")} />
    <CreateCells>{children}</CreateCells>
  </div>
);

/** Returns a key handler for a field of the create item: Enter saves, Escape closes. */
export const useCreateKeyDown = (save: () => void): ((e: KeyboardEvent) => void) => {
  const { close } = useCreate();
  return (e) => {
    if (e.key === "Enter") {
      e.preventDefault();
      save();
    } else if (e.key === "Escape") {
      e.preventDefault();
      close();
    }
  };
};

export interface CreateActionsProps {
  onSave: () => void;
  /** The status of the create request, which shows on the confirm button. */
  status?: status.Variant;
}

/** The confirm and cancel buttons of a create item, at the end of its last column. */
export const CreateActions = ({ onSave, status }: CreateActionsProps): ReactElement => {
  const { close } = useCreate();
  return (
    <Flex.Box
      x
      gap="small"
      justify="end"
      className={CSS.BE("collection-table", "actions")}
    >
      <Button.Button
        variant="filled"
        size="small"
        tooltip="Create"
        aria-label="Create"
        status={status === "loading" ? "loading" : undefined}
        onClick={onSave}
      >
        <Icon.Check />
      </Button.Button>
      <Button.Button
        variant="text"
        size="small"
        tooltip="Cancel"
        aria-label="Cancel"
        onClick={close}
      >
        <Icon.Close />
      </Button.Button>
    </Flex.Box>
  );
};

/**
 * A searchable list of items in columns, with a create action and a context menu for
 * the selected items. An item created in place lists at the top until the page closes,
 * so it does not jump to its sorted place.
 */
export const Table = <K extends record.Key, E extends record.Keyed<K>>({
  list,
  columns,
  noun,
  menu,
  createLabel,
  create,
  onCreate,
  selected: initial,
  onShowSelected,
  children,
}: TableProps<K, E>): ReactElement => {
  const {
    data,
    getItem,
    subscribe,
    more,
    search,
    answered = true,
    status: query,
  } = list;
  const [term, setTerm] = useState("");
  const [selected, setSelected] = useState<K[]>(initial == null ? [] : [initial]);
  const [prevInitial, setPrevInitial] = useState(initial);
  if (initial !== prevInitial) {
    setPrevInitial(initial);
    if (initial != null) setSelected([initial]);
  }
  const [creating, setCreating] = useState<"open" | "closing" | null>(null);
  // A new round remounts the create item, so it starts empty after each create.
  const [round, setRound] = useState(0);
  const [fresh, setFresh] = useState<record.Key[]>([]);
  const menuProps = Menu.useContextMenu();
  const handleSearch = (next: string): void => {
    setTerm(next);
    search(next);
  };
  const markFresh = (key: record.Key): void =>
    setFresh((prev) => [key, ...prev.filter((k) => k !== key)]);
  const handleCreate = (): void => {
    if (create != null) {
      setCreating("open");
      return;
    }
    void onCreate?.()?.then((key) => {
      if (key != null) markFresh(key);
    });
  };
  const handleCreated = (key: record.Key): void => {
    markFresh(key);
    setRound((r) => r + 1);
  };
  const handleClose = (): void => setCreating((c) => (c == null ? null : "closing"));
  const present = new Map<record.Key, K>(data.map((k) => [k, k]));
  const freshShown = fresh.flatMap((k) => {
    const shown = present.get(k);
    return shown == null ? [] : [shown];
  });
  const freshSet = new Set<record.Key>(freshShown);
  const ordered =
    freshShown.length === 0
      ? data
      : [...freshShown, ...data.filter((k) => !freshSet.has(k))];
  return (
    <Select.Frame<K, E>
      multiple
      data={ordered}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={more}
      value={selected}
      onChange={setSelected}
    >
      <Menu.ContextMenu menu={menu} {...menuProps} />
      <ScrollTo data={ordered} itemKey={initial} onShow={onShowSelected} />
      <Flex.Box y gap="medium" className={CSS.B("collection-table")}>
        <Flex.Box x wrap align="center" justify="between" gap="medium">
          <Input.Text
            value={term}
            onChange={handleSearch}
            placeholder={`Search ${noun}`}
            startContent={<Icon.Search />}
            className={CSS.BE("collection-table", "search")}
          />
          {createLabel != null && (
            <Button.Button
              variant="filled"
              onClick={handleCreate}
              disabled={creating === "open"}
            >
              <Icon.Add />
              {createLabel}
            </Button.Button>
          )}
        </Flex.Box>
        <Page.Card flush>
          <div className={CSS.BE("collection-table", "scroll")}>
            <div className={CSS.BE("collection-table", "columns")}>
              <List.Columns columns={columns}>
                <List.Headings checkable />
                {creating != null && create != null && (
                  <div
                    className={CSS.cls(
                      CSS.BE("collection-table", "reveal"),
                      creating === "closing" &&
                        CSS.BEM("collection-table", "reveal", "closing"),
                    )}
                    onAnimationEnd={(e) => {
                      if (creating === "closing" && e.target === e.currentTarget)
                        setCreating(null);
                    }}
                  >
                    <div>
                      <CreateContext
                        value={{
                          close: handleClose,
                          creating: markFresh,
                          created: handleCreated,
                        }}
                      >
                        <Fragment key={round}>{create}</Fragment>
                      </CreateContext>
                    </div>
                  </div>
                )}
                <MenuContext value={menuProps}>
                  <FreshContext value={freshSet}>
                    <List.Scroll onContextMenu={menuProps.open}>
                      <List.Items<K>
                        emptyContent={
                          query?.variant === "error" ? (
                            <Status.Summary
                              center
                              status={query}
                              className={CSS.BE("collection-table", "empty")}
                            />
                          ) : (
                            answered &&
                            creating == null && (
                              <Status.Summary
                                center
                                variant="disabled"
                                hideIcon
                                className={CSS.BE("collection-table", "empty")}
                              >
                                No {noun}
                              </Status.Summary>
                            )
                          )
                        }
                      >
                        {children}
                      </List.Items>
                    </List.Scroll>
                  </FreshContext>
                </MenuContext>
              </List.Columns>
            </div>
          </div>
        </Page.Card>
      </Flex.Box>
    </Select.Frame>
  );
};
