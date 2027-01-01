// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { bounds, type destructor, type location, type record } from "@synnaxlabs/x";
import {
  defaultRangeExtractor,
  observeElementOffset,
  type observeElementRect,
  type Range,
  useVirtualizer,
  type Virtualizer,
} from "@tanstack/react-virtual";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefCallback,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { Component } from "@/component";
import { context } from "@/context";
import {
  createResizeObserver,
  useCombinedRefs,
  useInitializerRef,
  useSyncedRef,
} from "@/hooks";
import { type Elements, ElementsContext, ItemsContext } from "@/list/scope";
import { scrollBehavior } from "@/util";

/** Function interface for getting items from a list by key(s). */
export interface GetItem<K extends record.Key, E extends record.Keyed<K> | undefined>
  extends GetSingleItem<K, E>, GetMultipleItems<K, E> {}

/** Reads one item by key. */
export interface GetSingleItem<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
> {
  (key: K): E | undefined;
}

/** Reads many items at once, dropping any key with no item. */
export interface GetMultipleItems<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
> {
  (keys: K[]): E[];
}

/** Joins a single-key and a multi-key reader into one {@link GetItem}. */
export const createGetItem = <
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
>(
  first: GetSingleItem<K, E>,
  second: GetMultipleItems<K, E>,
): GetItem<K, E> =>
  ((key: K | K[]) => {
    if (Array.isArray(key)) return second(key);
    return first(key);
  }) as GetItem<K, E>;

/** One item the enclosing frame asks its children to render. */
export interface ItemSpec<K extends record.Key = record.Key> {
  key: K;
  index: number;
  /** Pixel offset from the top of the list, set only when virtualized. */
  translate?: number;
}

export interface DataContextValue<K extends record.Key = record.Key> {
  data: K[];
  /** The items to render: all of them, or the visible window when virtualized. */
  items: ItemSpec<K>[];
  /** The height of all items together when virtualized, and undefined otherwise. */
  totalSize?: number;
  sentinelRef?: RefCallback<HTMLDivElement>;
}

export interface UtilContextValue<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
> {
  /** Attaches the scroll container. */
  ref: RefCallback<HTMLDivElement | null>;
  /** Attaches the element that holds the rendered items. */
  itemsRef: RefCallback<HTMLDivElement | null>;
  getItem?: GetItem<K, E>;
  subscribe?: (callback: () => void, key: K) => () => void;
  scrollToIndex: (index: number, direction?: location.Y) => void;
  itemHeight?: number;
  /** Reads the keys as they are now. It keeps its identity as the keys change. */
  getData: () => K[];
  /** Calls the listener after each commit that changes the keys. */
  subscribeData: (listener: () => void) => destructor.Destructor;
}

const [DataContext, useDataContext] = context.create<DataContextValue>({
  displayName: "List.DataContext",
  providerName: "List.Frame",
});

const [UtilContext, useUtilCtx] = context.create<UtilContextValue>({
  displayName: "List.UtilContext",
  providerName: "List.Frame",
});

export const useUtilContext = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>(): UtilContextValue<K, E> =>
  useUtilCtx("List.useUtilContext") as unknown as UtilContextValue<K, E>;

/**
 * Props for {@link Frame}. A data hook such as `useStaticData` supplies most of them.
 */
export interface FrameProps<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>
  extends PropsWithChildren, Pick<UtilContextValue<K, E>, "getItem" | "subscribe"> {
  /** The keys to render, in order. */
  data: K[];
  /** Whether to render only the visible window. Needed above a few hundred items. */
  virtual?: boolean;
  /** Extra items to render past each edge of the visible window. */
  overscan?: number;
  /** Row height in pixels. Virtualization estimates from it. */
  itemHeight?: number;
  /** Called when the list scrolls near its end. */
  onFetchMore?: () => void;
  /** Keys of items to keep mounted while they are out of view. */
  pinned?: K[];
}

/** @returns a scroller for the enclosing {@link Frame}, stable as the list scrolls. */
export const useScroller = <K extends record.Key = record.Key>(): Pick<
  UtilContextValue<K>,
  "scrollToIndex"
> => {
  const { scrollToIndex } = useUtilCtx("List.useScroller");
  return { scrollToIndex };
};

/**
 * useItemHeight returns the row height the enclosing Frame was given. It reads the
 * util context, which does not change as the list scrolls.
 */
export const useItemHeight = (): number | undefined =>
  useUtilCtx("List.useItemHeight").itemHeight;

/**
 * Reads the item for a key from the enclosing {@link Frame} and re-renders the caller
 * when that one item changes. Use it inside a list item, so the list does not re-render
 * on every entry update.
 */
export const useItem = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>(
  key: K | undefined,
): E | undefined => {
  const { getItem, subscribe } = useUtilCtx(
    "List.useItem",
  ) as unknown as UtilContextValue<K, E>;
  return useSyncExternalStore(
    (callback) => {
      if (subscribe == null || key == null) return () => {};
      return subscribe(callback, key);
    },
    () => (key == null ? undefined : getItem?.(key)),
    () => undefined as E | undefined,
  );
};

/**
 * Reads the full state of the enclosing {@link Frame}: the keys, the visible window,
 * and the item readers. It re-renders on every scroll, so prefer {@link useItem} inside
 * an item.
 */
export const useData = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>(): DataContextValue<K> & UtilContextValue<K, E> => {
  const { data, items, totalSize, sentinelRef } = useDataContext(
    "List.useData",
  ) as DataContextValue<K>;
  const {
    ref,
    itemsRef,
    getItem,
    scrollToIndex,
    subscribe,
    itemHeight,
    getData,
    subscribeData,
  } = useUtilCtx("List.useData") as unknown as UtilContextValue<K, E>;
  return {
    data,
    items,
    totalSize,
    ref,
    itemsRef,
    getItem,
    scrollToIndex,
    subscribe,
    itemHeight,
    getData,
    subscribeData,
    sentinelRef,
  };
};

/**
 * @returns a ref for the scroll container that fetches when it first mounts, and again
 * on each new mount while the list is empty, so reopening a failed list retries it.
 */
const useFetchMoreRefCallback = (
  onFetchMore: (() => void) | undefined,
  empty: boolean,
) => {
  const onFetchMoreRef = useSyncedRef(onFetchMore);
  // A frame that opts out of memoization passes the same container on every render.
  const containerRef = useRef<HTMLDivElement | null>(null);
  return (el: HTMLDivElement | null) => {
    if (el == null || el === containerRef.current) return;
    const first = containerRef.current == null;
    containerRef.current = el;
    if (first || empty) onFetchMoreRef.current?.();
  };
};

interface UseIntersectionFetchMoreReturn {
  containerRef: RefCallback<HTMLDivElement>;
  sentinelRef: RefCallback<HTMLDivElement>;
}

const SCROLL_THRESHOLD_PX = 100;

const useIntersectionFetchMore = (
  onFetchMore: (() => void) | undefined,
  dataLength: number,
): UseIntersectionFetchMoreReturn => {
  const onFetchMoreRef = useSyncedRef(onFetchMore);
  const isFetchingRef = useRef(false);
  const observerRef = useRef<IntersectionObserver | null>(null);
  const containerElRef = useRef<HTMLDivElement | null>(null);
  const sentinelElRef = useRef<HTMLDivElement | null>(null);

  // New data ends the fetch in flight. A layout effect, so no intersection reported
  // after the commit reads the old flag.
  useLayoutEffect(() => {
    isFetchingRef.current = false;
  }, [dataLength]);

  const setupObserver = () => {
    observerRef.current?.disconnect();
    observerRef.current = null;

    const container = containerElRef.current;
    const sentinel = sentinelElRef.current;
    if (container == null || sentinel == null) return;

    observerRef.current = new IntersectionObserver(
      (entries) => {
        if (entries[0]?.isIntersecting === true && !isFetchingRef.current) {
          isFetchingRef.current = true;
          onFetchMoreRef.current?.();
        }
      },
      {
        root: container,
        rootMargin: `0px 0px ${SCROLL_THRESHOLD_PX}px 0px`,
        threshold: 0,
      },
    );
    observerRef.current.observe(sentinel);
  };

  const containerRef = (el: HTMLDivElement | null) => {
    containerElRef.current = el;
    setupObserver();
  };

  const sentinelRef = (el: HTMLDivElement | null) => {
    sentinelElRef.current = el;
    setupObserver();
  };

  return { containerRef, sentinelRef };
};

// The data context changes with the keys, and React re-renders its readers under a
// nested frame too. A reader that needs the keys only when it acts uses this instead.
const useDataReader = <K extends record.Key>(
  data: K[],
): Pick<UtilContextValue<K>, "getData" | "subscribeData"> => {
  const dataRef = useSyncedRef(data);
  const listenersRef = useInitializerRef(() => new Set<() => void>());
  // React cleans up every effect of a commit before it runs any, so a listener that
  // changes in the same commit as the keys never runs with its old closure.
  useEffect(() => {
    for (const listener of listenersRef.current) listener();
  }, [data]);
  return {
    getData: () => dataRef.current,
    subscribeData: (listener) => {
      listenersRef.current.add(listener);
      return () => {
        listenersRef.current.delete(listener);
      };
    },
  };
};

const focusedKey = (elements: Map<record.Key, HTMLElement>): record.Key | null => {
  const { activeElement } = document;
  if (activeElement == null) return null;
  for (const [key, element] of elements)
    if (element.contains(activeElement)) return key;
  return null;
};

const useElements = (
  elementsRef: RefObject<Map<record.Key, HTMLElement>>,
  pin: Elements["pin"],
): Elements => {
  const setElement = (key: record.Key, element: HTMLElement | null) => {
    if (element == null) elementsRef.current.delete(key);
    else elementsRef.current.set(key, element);
  };
  const getElement = (key: record.Key) => elementsRef.current.get(key);
  return { setElement, getElement, pin };
};

// A static frame mounts every item, so nothing needs pinning.
const NO_PIN = (): void => {};

const INITIAL_WINDOW_HEIGHT = 800;

const NO_INDEXES: ReadonlySet<number> = new Set();

// A browser resets the scroll offset of an element that leaves the document, such as
// the content of a hidden tab, with no scroll event. The element's size drops to zero
// and comes back, so a resize reads the offset again.
const observeOffset: typeof observeElementOffset = (instance, cb) => {
  const unobserve = observeElementOffset(instance, cb);
  const el = instance.scrollElement;
  if (el == null) return unobserve;
  const resize = createResizeObserver(() => {
    if (el.scrollTop !== instance.scrollOffset) cb(el.scrollTop, false);
  });
  resize.observe(el);
  return () => {
    unobserve?.();
    resize.disconnect();
  };
};

// As the virtualizer does by default, but safe in a render that a ResizeObserver
// callback causes.
const observeRect: typeof observeElementRect = (instance, cb) => {
  const el: Element | null = instance.scrollElement;
  if (el == null) return;
  const measure = (): void => cb({ width: el.clientWidth, height: el.clientHeight });
  measure();
  const resize = createResizeObserver(measure);
  resize.observe(el);
  return () => resize.disconnect();
};

const VirtualFrame = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>({
  data,
  getItem,
  subscribe,
  children,
  onFetchMore,
  overscan = 10,
  itemHeight = 33,
  pinned,
}: FrameProps<K, E>): ReactElement => {
  "use no memo"; // useVirtualizer returns one instance whose reads change in place.
  /* eslint-disable no-restricted-syntax */
  // State, not a ref: the virtualizer adopts a remounted scroll container only when
  // this frame renders. A dialog remounts it without rendering the frame.
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const [scrollMargin, setScrollMargin] = useState(0);
  // Content above the items in the scroll container shifts them down. The container is
  // positioned (Scroll.css), so offsetTop measures that shift and ignores scrolling. It
  // changes when that content resizes, hides, mounts, or unmounts.
  const itemsRef = useCallback((el: HTMLDivElement | null) => {
    if (el == null) return;
    const measure = () => setScrollMargin(el.offsetTop);
    const resize = createResizeObserver(measure);
    const observeAbove = () => {
      resize.disconnect();
      for (let s = el.previousElementSibling; s != null; s = s.previousElementSibling)
        resize.observe(s);
    };
    const mutation = new MutationObserver(() => {
      observeAbove();
      measure();
    });
    if (el.parentElement != null)
      mutation.observe(el.parentElement, { childList: true });
    observeAbove();
    measure();
    return () => {
      resize.disconnect();
      mutation.disconnect();
    };
  }, []);
  const fetchMoreRef = useFetchMoreRefCallback(onFetchMore, data.length === 0);
  const refCallback = useCombinedRefs<HTMLDivElement>(fetchMoreRef, setScrollEl);
  const dataRef = useSyncedRef(data);
  const pinnedRef = useRef<record.Key | null>(null);
  const elementsRef = useInitializerRef(() => new Map<record.Key, HTMLElement>());
  // The indexes of the rows that are mounted only because they are pinned.
  const pinnedOutsideRef = useRef<ReadonlySet<number>>(NO_INDEXES);
  const indexesRef = useRef<number[]>([]);
  const extract = useCallback(
    (range: Range, keys: readonly record.Key[], pinned?: readonly record.Key[]) => {
      let indexes = defaultRangeExtractor(range);
      let outside: Set<number> | undefined;
      const addPinned = (key: record.Key): void => {
        const index = keys.indexOf(key);
        if (index === -1 || indexes.includes(index)) return;
        if (outside == null) outside = new Set();
        outside.add(index);
      };
      if (pinnedRef.current != null) addPinned(pinnedRef.current);
      // The item that holds the focus stays mounted, so rows that land above it cannot
      // push it out of the window before a scroll to it lands, such as during a rename.
      const focused = focusedKey(elementsRef.current);
      if (focused != null) addPinned(focused);
      if (pinned != null) for (const key of pinned) addPinned(key);
      if (outside != null) indexes = [...indexes, ...outside].sort((a, b) => a - b);
      pinnedOutsideRef.current = outside ?? NO_INDEXES;
      indexesRef.current = indexes;
      return indexes;
    },
    [elementsRef],
  );
  // The virtualizer extracts the range again only when an input changes, so a new
  // extractor mounts a pinned row that is out of view.
  const [pinExtractor, setRangeExtractor] = useState(() => extract);
  const rangeExtractor = useMemo(
    () => (range: Range) => pinExtractor(range, data, pinned),
    [pinExtractor, data, pinned],
  );
  const pin = useCallback(
    (key: record.Key | null) => {
      pinnedRef.current = key;
      if (key == null) return;
      const keys: readonly record.Key[] = dataRef.current;
      const index = keys.indexOf(key);
      if (index !== -1 && !indexesRef.current.includes(index))
        setRangeExtractor(
          () =>
            (
              range: Range,
              keys: readonly record.Key[],
              pinned?: readonly record.Key[],
            ) =>
              extract(range, keys, pinned),
        );
    },
    [extract],
  );
  // eslint-disable-next-line synnax/react-compiler
  const virtualizer = useVirtualizer({
    count: data.length,
    getScrollElement: () => scrollEl,
    estimateSize: () => itemHeight,
    getItemKey: useCallback((index: number) => data[index] ?? index, [data]),
    // The container has no measured rect until an effect runs, and an unmeasured
    // window renders nothing. Assuming one keeps the mount commit from painting empty.
    initialRect: { width: 0, height: INITIAL_WINDOW_HEIGHT },
    observeElementOffset: observeOffset,
    observeElementRect: observeRect,
    overscan,
    scrollMargin,
    rangeExtractor,
    onChange: useCallback(
      (v: Virtualizer<HTMLDivElement, HTMLDivElement>) => {
        const last = v
          .getVirtualItems()
          .findLast(({ index }) => !pinnedOutsideRef.current.has(index));
        if (last?.index === data.length - 1) onFetchMore?.();
      },
      [data.length, onFetchMore],
    ),
  });

  const scrollToIndex = useCallback(
    (index: number) => virtualizer.scrollToIndex(index),
    [virtualizer],
  );
  const elements = useElements(elementsRef, pin);
  const { getData, subscribeData } = useDataReader(data);
  const virtualItems = virtualizer.getVirtualItems();
  const totalSize = virtualizer.getTotalSize();
  const dataCtxValue = useMemo<DataContextValue<K>>(
    () => ({
      data,
      totalSize,
      items: virtualItems.map(({ index, start }) => ({
        key: data.at(index)!,
        index,
        translate: start - scrollMargin,
      })),
    }),
    [data, totalSize, virtualItems, scrollMargin],
  );

  const utilCtxValue = useMemo<UtilContextValue<K, E>>(
    () => ({
      ref: refCallback,
      itemsRef,
      getItem,
      scrollToIndex,
      subscribe,
      itemHeight,
      getData,
      subscribeData,
    }),
    [
      refCallback,
      itemsRef,
      scrollToIndex,
      getItem,
      subscribe,
      itemHeight,
      getData,
      subscribeData,
    ],
  );

  /* eslint-enable no-restricted-syntax */
  return (
    <DataContext value={dataCtxValue}>
      <UtilContext value={utilCtxValue as unknown as UtilContextValue}>
        <ElementsContext value={elements}>{children}</ElementsContext>
      </UtilContext>
    </DataContext>
  );
};

const StaticFrame = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>({
  data,
  getItem,
  subscribe,
  children,
  onFetchMore,
  itemHeight,
}: FrameProps<K, E>): ReactElement => {
  const itemsElRef = useRef<HTMLDivElement | null>(null);
  const itemsRef = (el: HTMLDivElement | null) => {
    itemsElRef.current = el;
  };
  const scrollToIndex = (index: number, direction?: location.Y) => {
    const container = itemsElRef.current;
    if (container == null) return;
    let step = 0;
    if (direction != null) step = direction === "top" ? 1 : -1;
    let scrollTo: number;
    const idealHover = index + step;
    if (bounds.contains({ lower: 0, upper: container.children.length }, idealHover))
      scrollTo = idealHover;
    else scrollTo = index;
    const child = container.children[scrollTo] as HTMLElement | undefined;
    child?.scrollIntoView({
      block: "nearest",
      inline: "nearest",
      behavior: scrollBehavior(),
    });
  };
  const elementsRef = useInitializerRef(() => new Map<record.Key, HTMLElement>());
  const elements = useElements(elementsRef, NO_PIN);
  const { getData, subscribeData } = useDataReader(data);

  const initialFetchCallback = useFetchMoreRefCallback(onFetchMore, data.length === 0);
  const { containerRef: intersectionContainerRef, sentinelRef } =
    useIntersectionFetchMore(onFetchMore, data.length);
  const refCallback = useCombinedRefs(initialFetchCallback, intersectionContainerRef);

  const dataCtxValue: DataContextValue<K> = {
    data,
    items: data.map((key, index) => ({ key, index })),
    sentinelRef,
  };
  const utilCtxValue: UtilContextValue<K, E> = {
    ref: refCallback,
    itemsRef,
    getItem,
    scrollToIndex,
    subscribe,
    itemHeight,
    getData,
    subscribeData,
  };
  return (
    <DataContext value={dataCtxValue}>
      <UtilContext value={utilCtxValue as unknown as UtilContextValue}>
        <ElementsContext value={elements}>{children}</ElementsContext>
      </UtilContext>
    </DataContext>
  );
};

/** {@link Frame} before memoization. Prefer `Frame`. */
export const BaseFrame = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>({
  virtual = false,
  ...rest
}: FrameProps<K, E>): ReactElement => (
  // A nested frame starts a new list, so its content is not a row of the outer one.
  <ItemsContext value={null}>
    {virtual ? <VirtualFrame {...rest} /> : <StaticFrame {...rest} />}
  </ItemsContext>
);

/**
 * Holds the data for a list and hands it to its children through context. It renders no
 * element of its own: pair it with {@link Scroll} and {@link Items}.
 *
 * @example
 * <List.Frame {...List.useStaticData({ data })}>
 *   <List.Scroll>
 *     <List.Items>{(p) => <List.Item {...p} />}</List.Items>
 *   </List.Scroll>
 * </List.Frame>
 */
export const Frame = Component.memo(BaseFrame);
