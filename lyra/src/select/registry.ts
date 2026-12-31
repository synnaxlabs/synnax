// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, map, type record, search } from "@synnaxlabs/x";
import { useLayoutEffect, useReducer, useRef, useSyncExternalStore } from "react";

import { context } from "@/context";
import { CSS } from "@/css";
import { useInitializerRef } from "@/hooks";
import { Store } from "@/store";

interface FixedItem {
  element: HTMLElement | null;
  text: string | undefined;
  pinned: boolean;
  hidden: boolean;
}

/** How a fixed item takes part in the search. */
export interface ItemOptions {
  /** The text the search matches. Without it, the search reads the element's text. */
  text?: string;
  /** Whether the item sits outside the list, so the search never hides it. */
  pinned?: boolean;
}

const isHidden = (
  element: HTMLElement | null,
  { text, pinned = false }: ItemOptions,
  term: string,
): boolean =>
  !pinned && element != null && !search.matches(text ?? element.textContent, term);

/**
 * Registry tracks the parts of a select that live outside its data: fixed items, the
 * position of the data block among them, and the label elements triggers show.
 */
export interface Registry {
  /**
   * Records a fixed item's element, hiding it when its text misses the search term. A
   * pinned item is never hidden.
   */
  setItem: (
    key: record.Key,
    element: HTMLElement | null,
    options?: ItemOptions,
  ) => void;
  removeItem: (key: record.Key) => void;
  setBlock: (element: HTMLElement | null) => void;
  /**
   * @returns every visible option in page order: fixed items, with the data keys at the
   * data block's position, or after the fixed items when no block is rendered.
   */
  getOrder: (data: record.Key[]) => record.Key[];
  getElement: (key: record.Key) => HTMLElement | null;
  hasItem: (key: record.Key) => boolean;
  /** @returns whether the element is a pinned fixed item. */
  isPinned: (element: Element) => boolean;
  /** Sets which option elements open a context menu. Null means that none does. */
  setHasMenu: (hasMenu: ((option: HTMLElement) => boolean) | null) => void;
  /** @returns whether the option opens a context menu. */
  hasMenu: (option: HTMLElement) => boolean;
  /** @returns the plain text a fixed item registered, if any. */
  getText: (key: record.Key) => string | undefined;
  /** @returns whether the search term hides the fixed item with the given key. */
  isHidden: (key: record.Key) => boolean;
  /** @returns the number of unpinned fixed items the search has not hidden. */
  countVisible: () => number;
  /** @returns whether an unpinned fixed item has the name as its text, in any case. */
  hasName: (name: string) => boolean;
  /** @returns the search term. */
  getTerm: () => string;
  /** Sets the search term and hides the unpinned fixed items whose text misses it. */
  setTerm: (term: string) => void;
  /** @returns the element a fixed item's label renders into, created on first use. */
  getLabel: (key: record.Key) => HTMLElement;
  /** Subscribes to changes for one key, or to every change when key is omitted. */
  subscribe: (listener: () => void, key?: record.Key) => destructor.Destructor;
}

const BLOCK = Symbol("block");

const compareDocument = (a: HTMLElement, b: HTMLElement): number =>
  a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING ? -1 : 1;

const useRegistry = (): Registry => {
  const { notifyListeners, subscribe } = Store.useKeyedListeners<record.Key>();
  const itemsRef = useInitializerRef(() => new Map<record.Key, FixedItem>());
  const labelsRef = useInitializerRef(() => new Map<record.Key, HTMLElement>());
  const blockRef = useRef<HTMLElement | null>(null);
  const termRef = useRef("");
  const hasMenuRef = useRef<((option: HTMLElement) => boolean) | null>(null);
  return {
    setItem: (key, element, options = {}) => {
      const { text, pinned = false } = options;
      const prev = itemsRef.current.get(key);
      const hidden = isHidden(element, options, termRef.current);
      if (
        prev?.element === element &&
        prev?.text === text &&
        prev?.pinned === pinned &&
        prev?.hidden === hidden
      )
        return;
      itemsRef.current.set(key, { element, text, pinned, hidden });
      notifyListeners(key);
    },
    removeItem: (key) => {
      if (!itemsRef.current.delete(key)) return;
      notifyListeners(key);
    },
    setBlock: (element) => {
      blockRef.current = element;
      notifyListeners([]);
    },
    getOrder: (data) => {
      const mounted: [HTMLElement, record.Key | typeof BLOCK][] = [];
      const unmounted: record.Key[] = [];
      itemsRef.current.forEach(({ element, hidden }, key) => {
        if (hidden) return;
        if (element == null) unmounted.push(key);
        else mounted.push([element, key]);
      });
      const block = blockRef.current;
      if (block != null) mounted.push([block, BLOCK]);
      mounted.sort(([a], [b]) => compareDocument(a, b));
      const order: record.Key[] = [...unmounted];
      mounted.forEach(([, key]) => {
        if (key === BLOCK) order.push(...data);
        else order.push(key);
      });
      if (block == null) order.push(...data);
      return order;
    },
    getElement: (key) => itemsRef.current.get(key)?.element ?? null,
    hasItem: (key) => itemsRef.current.has(key),
    isPinned: (element) =>
      Array.from(itemsRef.current.values()).some(
        (item) => item.pinned && item.element === element,
      ),
    setHasMenu: (hasMenu) => {
      hasMenuRef.current = hasMenu;
    },
    hasMenu: (option) => hasMenuRef.current?.(option) ?? false,
    getText: (key) => itemsRef.current.get(key)?.text,
    isHidden: (key) => itemsRef.current.get(key)?.hidden ?? false,
    getTerm: () => termRef.current,
    setTerm: (term) => {
      if (term === termRef.current) return;
      termRef.current = term;
      const changed: record.Key[] = [];
      itemsRef.current.forEach((item, key) => {
        const hidden = isHidden(item.element, item, term);
        if (hidden === item.hidden) return;
        item.hidden = hidden;
        changed.push(key);
      });
      notifyListeners(changed);
    },
    countVisible: () => {
      let count = 0;
      for (const { hidden, pinned } of itemsRef.current.values())
        if (!hidden && !pinned) count++;
      return count;
    },
    hasName: (name) => {
      const lower = name.toLowerCase();
      for (const { text, pinned } of itemsRef.current.values())
        if (!pinned && text?.toLowerCase() === lower) return true;
      return false;
    },
    getLabel: (key) =>
      map.getOrInsert(labelsRef.current, key, () => {
        const label = document.createElement("span");
        label.className = CSS.BE("select", "fixed-label");
        return label;
      }),
    subscribe,
  };
};

const [RegistryContext, useRegistryContext] = context.create<Registry>({
  displayName: "Select.RegistryContext",
  providerName: "Select.Frame",
});

export { RegistryContext, useRegistry, useRegistryContext };

const useRegistryValue = <T>(
  name: string,
  get: (registry: Registry, key?: record.Key) => T,
  key?: record.Key,
): T => {
  const registry = useRegistryContext(name);
  const subscribe = (listener: () => void) => registry.subscribe(listener, key);
  const getSnapshot = () => get(registry, key);
  const value = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  // Items register in layout effects, after their readers render, and the store above
  // subscribes only after paint. Listening from a layout effect as well re-renders the
  // reader before it paints a stale value.
  const [, rerender] = useReducer((n: number) => n + 1, 0);
  useLayoutEffect(() => {
    const check = (): void => {
      if (getSnapshot() !== value) rerender();
    };
    check();
    return subscribe(check);
  }, [subscribe, getSnapshot, value]);
  return value;
};

const isFixed = (registry: Registry, key?: record.Key): boolean =>
  key != null && registry.hasItem(key);

const getText = (registry: Registry, key?: record.Key): string | undefined =>
  key == null ? undefined : registry.getText(key);

const countVisible = (registry: Registry): number => registry.countVisible();

const getTerm = (registry: Registry): string => registry.getTerm();

const isSearching = (registry: Registry): boolean => registry.getTerm() !== "";

const isHiddenItem = (registry: Registry, key?: record.Key): boolean =>
  key != null && registry.isHidden(key);

/** @returns whether a fixed item with the given key is registered in the frame. */
export const useIsFixed = (key: record.Key | undefined): boolean =>
  useRegistryValue("Select.useIsFixed", isFixed, key);

/** @returns the plain text of the fixed item with the given key, if it has one. */
export const useText = (key: record.Key | undefined): string | undefined =>
  useRegistryValue("Select.useText", getText, key);

/**
 * @returns the number of unpinned fixed items the search has not hidden. It re-renders
 * the caller whenever an item registers, unregisters, or changes visibility.
 */
export const useVisibleCount = (): number =>
  useRegistryValue("Select.useVisibleCount", countVisible);

/** @returns the search term. It re-renders the caller whenever the term changes. */
export const useTerm = (): string => useRegistryValue("Select.useTerm", getTerm);

/** @returns whether a search term is set. It re-renders the caller as that changes. */
export const useSearching = (): boolean =>
  useRegistryValue("Select.useSearching", isSearching);

/**
 * @returns whether an unpinned fixed item has the name as its text, in any case. It
 * re-renders the caller whenever an item registers, unregisters, or changes.
 */
export const useHasName = (name: string): boolean =>
  useRegistryValue("Select.useHasName", (registry) => registry.hasName(name));

/** @returns whether the search term hides the fixed item with the given key. */
export const useIsHidden = (key: record.Key): boolean =>
  useRegistryValue("Select.useIsHidden", isHiddenItem, key);
