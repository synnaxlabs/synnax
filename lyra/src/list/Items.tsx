// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/list/Items.css";

import type { record } from "@synnaxlabs/x";
import type { ReactNode } from "react";

import { Component } from "@/component";
import { CSS } from "@/css";
import { type ItemSpec, useData } from "@/list/Frame";
import type { ItemRenderProp, ItemRenderProps } from "@/list/Item";
import { ItemsContext, useElementsContext, useScrollContext } from "@/list/scope";

/** Props for {@link Items}. */
export interface ItemsProps<K extends record.Key = record.Key> {
  /**
   * Renders one item. Its element is reused while the item's key, index, and offset
   * stay the same, so read item data through a hook such as `useItem`.
   */
  children: ItemRenderProp<K>;
  /** Rendered in place of the items when the list is empty. */
  emptyContent?: ReactNode;
}

interface SlotProps<K extends record.Key> extends Pick<
  ItemRenderProps<K>,
  "itemKey" | "index" | "translate"
> {
  render: ItemRenderProp<K>;
}

// A memoized slot lets React skip an item whose key, index, and offset are unchanged,
// so a scroll or a data change renders only the items that moved or appeared. A new
// render function renders every item again.
const Slot = Component.memo(
  <K extends record.Key>({ render, itemKey, index, translate }: SlotProps<K>) =>
    render({ key: itemKey, index, itemKey, translate }),
);

// Returns the React key of each item. When two children have one key, React can leave
// one of them on screen after both go, so an item that repeats a key gets a key of its
// own.
const reactKeysOf = <K extends record.Key>(items: ItemSpec<K>[]): record.Key[] => {
  const seen = new Set<K>();
  return items.map(({ key, index }) => {
    if (seen.has(key)) return `${key}-${index}`;
    seen.add(key);
    return key;
  });
};

const BaseItems = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K>,
>({
  children,
  emptyContent,
}: ItemsProps<K>): ReactNode => {
  const scrollRef = useScrollContext("List.Items");
  const { ref, itemsRef, items, totalSize, data, sentinelRef } = useData<K, E>();
  const { setElement } = useElementsContext("List.Items");
  if (scrollRef !== ref)
    throw new Error("List.Items must be inside the List.Scroll of its own List.Frame");
  if (data.length === 0) return emptyContent;
  const reactKeys = reactKeysOf(items);
  return (
    <div
      ref={itemsRef}
      className={CSS.BE("list", "virtualizer")}
      style={{ minHeight: totalSize }}
    >
      <ItemsContext value={setElement}>
        {items.map(({ key, index, translate }, i) => (
          <Slot<K>
            key={reactKeys[i]}
            itemKey={key}
            index={index}
            translate={translate}
            render={children}
          />
        ))}
      </ItemsContext>
      {sentinelRef != null && (
        <div
          ref={sentinelRef}
          className={CSS.BE("list", "sentinel")}
          aria-hidden="true"
        />
      )}
    </div>
  );
};

/**
 * Renders the visible items of a {@link Frame} inside the enclosing {@link Scroll},
 * handling virtualization, and shows `emptyContent` when there are none.
 *
 * @throws if no {@link Scroll} of the same {@link Frame} encloses it.
 */
export const Items = Component.memo(BaseItems);
