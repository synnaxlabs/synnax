// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  array,
  type location,
  type optional,
  type record,
  type runtime,
  unique,
} from "@synnaxlabs/x";
import { type KeyboardEvent, useEffect, useRef } from "react";

import { Cursor as BaseCursor } from "@/cursor";
import { Dialog } from "@/dialog";
import { useSyncedRef } from "@/hooks";
import { List } from "@/list";
import { openContextMenu } from "@/menu/keyboard";
import { useRegistryContext, useSearching, useTerm } from "@/select/registry";
import {
  type Cursor,
  type SelectionOrder,
  useCursor,
  type UseCursorProps,
  type UseCursorReturn,
} from "@/select/useCursor";
import { Shortcut } from "@/shortcut";

/** Extra information passed as a second argument to a selection's `onChange`. */
export interface UseOnChangeExtra<K extends record.Key = record.Key> {
  /** The key of the entry that was last clicked. */
  clicked: K | null;
}

/**
 * Props for {@link useSingle} when the selection can be cleared. Clicking the selected
 * entry clears it only when the click does not close a dialog.
 */
export interface UseSingleAllowNoneProps<K extends record.Key> {
  value?: K;
  onChange: (next: K | null, extra: UseOnChangeExtra<K>) => void;
  allowNone?: true;
  /** Whether to close the enclosing dialog after a selection. */
  closeDialogOnSelect?: boolean;
  /** Whether to select the first option whenever the value names none of them. */
  autoSelectOnNone?: boolean;
}

/**
 * Props for {@link useSingle} when a selection is mandatory. A pick never clears it.
 */
export interface UseSingleRequiredProps<K extends record.Key> {
  /**
   * The selected option. Absent shows no option as selected, such as for a field whose
   * items hold different values, until the user picks one.
   */
  value?: K;
  onChange: (next: K, extra: UseOnChangeExtra<K>) => void;
  allowNone: false | undefined;
  closeDialogOnSelect?: boolean;
  autoSelectOnNone?: boolean;
}

type CursorProps<K extends record.Key> = Pick<
  UseCursorProps<K>,
  "initialHover" | "searchVariant" | "keysActive" | "moveX"
> & {
  cursor?: Cursor;
  /**
   * The text of a search field other than `Select.Search`. A change puts the hover back
   * on `initialHover`, as a change in a `Select.Search` does.
   */
  searchText?: string;
};

type UseSingleInternalProps<K extends record.Key> =
  UseSingleAllowNoneProps<K> | UseSingleRequiredProps<K>;

/** Props for {@link useSingle}. */
export type UseSingleProps<K extends record.Key> = optional.Optional<
  UseSingleInternalProps<K>,
  "allowNone"
> &
  CursorProps<K> & {
    /** Called when the user picks the entry that is selected. */
    onReselect?: (key: K) => void;
  };

/** Props for {@link useMultiple}. */
export interface UseMultipleProps<K extends record.Key> extends CursorProps<K> {
  /** Whether the user can deselect the last remaining entry. Defaults to true. */
  allowNone?: boolean;
  value: K[];
  onChange: (next: K[], extra: UseOnChangeExtra<K>) => void;
  /**
   * Whether an unmodified click replaces the selection instead of adding to it. Shift
   * still extends, and Ctrl (⌘ on macOS) still toggles.
   */
  replaceOnSingle?: boolean;
  /** Whether to close the enclosing dialog after a selection. */
  closeDialogOnSelect?: boolean;
  /** Whether to select the first option whenever the value names none of them. */
  autoSelectOnNone?: boolean;
}

/**
 * hasModifier reports whether a pointer event carries a selection modifier, meaning
 * the gesture is aimed at the selection rather than at the item: shift extends a
 * range from the anchor, Ctrl (⌘ on macOS) toggles a single key, and ⌃ on macOS opens
 * the context menu. A row that activates on click routes to the enclosing selection
 * instead when this is true.
 */
export const hasModifier = (e: {
  shiftKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
}): boolean => e.shiftKey || e.ctrlKey || e.metaKey;

/**
 * opensMenu reports whether a click opens the context menu instead of acting on the
 * selection. On macOS, a ⌃ click does.
 */
export const opensMenu = (e: { ctrlKey: boolean }, os?: runtime.OS): boolean =>
  os === "macOS" && e.ctrlKey;

/** togglesKey reports whether a click toggles one key: ⌘ on macOS, Ctrl elsewhere. */
export const togglesKey = (
  e: { ctrlKey: boolean; metaKey: boolean },
  os?: runtime.OS,
): boolean => (os === "macOS" ? e.metaKey : e.ctrlKey || e.metaKey);

/** Return value for the {@link useSingle} and {@link useMultiple} hooks. */
export interface UseReturn<K extends record.Key> extends Omit<
  UseCursorReturn<K>,
  "setCursor" | "target"
> {
  /** Applies a click on the given key, honoring the held modifier keys. */
  onSelect: (key: K) => void;
  /** Replaces the selection outright, ignoring modifiers. */
  setSelected: (keys: K[]) => void;
  /** Empties the selection. A no-op when none is not allowed. */
  clear: () => void;
}

/**
 * @returns a function that finds the element of an option, fixed or in the list, or
 * undefined when the option is not rendered.
 */
export const useGetElement = (): ((key: record.Key) => HTMLElement | undefined) => {
  const registry = useRegistryContext("Select.Frame");
  const getRowElement = List.useGetElement();
  return (key) =>
    registry.hasItem(key)
      ? (registry.getElement(key) ?? undefined)
      : getRowElement(key);
};

/** Reads and acts on the options of the enclosing select by key. */
export const useOrder = <K extends record.Key>(): SelectionOrder<K> => {
  const registry = useRegistryContext("Select.Frame");
  const { scrollToIndex, getData, subscribeData } = List.useUtilContext<K>();
  const getElement = useGetElement();
  // The registry holds keys of every selection's type, so the order narrows them to K.
  const getOrder = () => registry.getOrder(getData()) as K[];
  const scrollTo = (key: K, direction: location.Y) => {
    const element = registry.getElement(key);
    if (element != null) element.scrollIntoView({ block: "nearest" });
    else scrollToIndex(getData().indexOf(key), direction);
  };
  const click = (key: K) => getElement(key)?.click();
  const doubleClick = (key: K) =>
    getElement(key)?.dispatchEvent(
      new MouseEvent("dblclick", { bubbles: true, cancelable: true }),
    );
  const contextMenu = (key: K) => {
    const element = getElement(key);
    if (element != null) openContextMenu(element);
  };
  return {
    getOrder,
    scrollTo,
    click,
    doubleClick,
    contextMenu,
    subscribe: (listener) => {
      const stopRegistry = registry.subscribe(listener);
      const stopData = subscribeData(listener);
      return () => {
        stopRegistry();
        stopData();
      };
    },
  };
};

// The keys a cursor starts from. A search lists its matches in their own order, so a
// hover then starts at the first match.
const useCursorStart = <K extends record.Key>(
  selected: K[],
  cursor: Cursor | undefined,
): K[] => {
  const searching = useSearching();
  return searching && cursor !== "selection" ? [] : selected;
};

/**
 * Drives a single-entry selection over the options of the enclosing frame, adding a
 * keyboard cursor and, when allowed, clear-on-reclick.
 */
export const useSingle = <K extends record.Key>({
  allowNone = false,
  onChange,
  value,
  closeDialogOnSelect = false,
  initialHover,
  searchText,
  searchVariant,
  cursor,
  keysActive,
  moveX,
  autoSelectOnNone = false,
  onReselect,
}: UseSingleProps<K>): UseReturn<K> => {
  const valueRef = useSyncedRef(value);
  const { close } = Dialog.useContext();
  const order = useOrder<K>();
  const { getOrder, subscribe } = order;
  const setSelected = (keys: K[]): void => onChange(keys[0], { clicked: null });
  const term = useTerm();
  const selected = useCursorStart(value == null ? [] : [value], cursor);
  const { setCursor, target, ...rest } = useCursor({
    order,
    selected,
    select: (key) => setSelected([key]),
    initialHover,
    searchText: searchText ?? term,
    searchVariant,
    cursor,
    keysActive,
    moveX,
  });
  useEffect(() => {
    if (!autoSelectOnNone) return;
    const select = (): void => {
      const order = getOrder();
      if (order.length > 0 && (value == null || !order.includes(value)))
        onChange(order[0], { clicked: order[0] });
    };
    select();
    return subscribe(select);
  }, [autoSelectOnNone, onChange, value, getOrder, subscribe]);
  const clear = () => {
    if (allowNone) onChange(null as unknown as K, { clicked: null });
  };
  const handleSelect = (key: K): void => {
    setCursor(key);
    if (valueRef.current === key) {
      onReselect?.(key);
      if (closeDialogOnSelect) close();
      else clear();
      return;
    }
    onChange(key, { clicked: key });
    if (closeDialogOnSelect) close();
  };
  List.usePin(target);
  return { onSelect: handleSelect, setSelected, clear, ...rest };
};

/**
 * Drives a multi-entry selection over the options of the enclosing frame. Shift extends
 * a range from the last click, Ctrl (⌘ on macOS) toggles one key, and a plain click
 * adds or removes unless `replaceOnSingle` is set. On macOS, a ⌃ click opens the
 * context menu, so it leaves the selection alone. The platform comes from the
 * enclosing `Shortcut.Provider`; outside one, Ctrl and ⌘ both toggle.
 */
export const useMultiple = <K extends record.Key>({
  value = [],
  replaceOnSingle = false,
  onChange,
  initialHover,
  searchText,
  searchVariant,
  cursor,
  keysActive,
  moveX,
  allowNone = true,
  closeDialogOnSelect = false,
  autoSelectOnNone = false,
}: UseMultipleProps<K>): UseReturn<K> => {
  const shiftValueRef = useRef<K | null>(null);
  const modifiers = BaseCursor.useModifiersRef();
  const { os } = Shortcut.useContext();
  const { close } = Dialog.useContext();
  const valueRef = useSyncedRef(value);
  const order = useOrder<K>();
  const { getOrder, subscribe } = order;
  // A keyboard move selects as a plain click does, so it also anchors the next shift.
  const select = (key: K): void => {
    shiftValueRef.current = key;
    onChange([key], { clicked: null });
  };
  const term = useTerm();
  const selected = useCursorStart(value, cursor);
  const { setCursor, target, ...rest } = useCursor({
    order,
    selected,
    select,
    initialHover,
    searchText: searchText ?? term,
    searchVariant,
    cursor,
    keysActive,
    moveX,
  });
  useEffect(() => {
    if (!autoSelectOnNone) return;
    const select = (): void => {
      const order = getOrder();
      if (order.length > 0 && !order.some((k) => value.includes(k)))
        onChange([order[0]], { clicked: order[0] });
    };
    select();
    return subscribe(select);
  }, [autoSelectOnNone, onChange, value, getOrder, subscribe]);
  const onSelect = (key: K): void => {
    if (opensMenu(modifiers.current, os)) return;
    setCursor(key);
    const shiftValue = shiftValueRef.current;
    let nextSelected: K[];
    const value = array.toArray(valueRef.current).filter((v) => v != null);
    const order = getOrder();
    const { shiftKey } = modifiers.current;
    if (togglesKey(modifiers.current, os) && replaceOnSingle)
      if (value.includes(key)) nextSelected = array.remove(value, key);
      else nextSelected = [...value, key];
    else if (shiftKey && shiftValue !== null && !order.includes(shiftValue)) {
      // The anchor left the order, so the click extends the selection by itself.
      nextSelected = [...value, key];
      shiftValueRef.current = key;
    } else if (shiftKey && shiftValue !== null) {
      // The click can come before the anchor.
      const [start, end] = [order.indexOf(key), order.indexOf(shiftValue)].sort(
        (a, b) => a - b,
      );
      const nextKeys = order.slice(start, end + 1);
      // The anchor is already deselected, so the check skips both ends.
      if (
        nextKeys.slice(1, nextKeys.length - 1).every((k) => value.includes(k)) &&
        value.includes(key)
      )
        nextSelected = value.filter((k) => !nextKeys.includes(k));
      else nextSelected = [...value, ...nextKeys];
      shiftValueRef.current = null;
    } else {
      shiftValueRef.current = key;
      if (replaceOnSingle)
        nextSelected = value.includes(key) && value.length === 1 ? [] : [key];
      else if (value.includes(key)) nextSelected = array.remove(value, key);
      else nextSelected = [...value, key];
    }
    const v = unique.unique(nextSelected);
    if (v.length === 0) {
      if (!allowNone) return;
      shiftValueRef.current = null;
    }
    onChange(v, { clicked: key });
    if (closeDialogOnSelect) close();
  };
  const clear = (): void => {
    if (allowNone) onChange([], { clicked: null });
  };
  const setSelected = (keys: K[]): void => onChange(keys, { clicked: null });
  List.usePin(target);
  return { onSelect, setSelected, clear, ...rest };
};

/**
 * Stops Enter from clicking a focused trigger while its options are open, as
 * {@link useCursor} gives that Enter to the hovered option.
 */
export const preventEnterWhileOpen = (e: KeyboardEvent, visible: boolean): void => {
  if (visible && e.key === "Enter") e.preventDefault();
};
