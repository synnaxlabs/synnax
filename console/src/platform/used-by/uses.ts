// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { resource } from "@synnaxlabs/client";
import { compare } from "@synnaxlabs/x";

/** Whether a use reads or writes the item. */
export type Direction = "read" | "write";

/** A resource that uses an item, with the direction of the use when it has one. */
export interface Use {
  id: resource.ID;
  direction?: Direction;
}

export interface ResolvedUse {
  resource: resource.Resource;
  direction?: Direction;
}

// The headings of the uses with a direction, in the order they show.
const HEADINGS: { direction: Direction; title: string }[] = [
  { direction: "write", title: "Written by" },
  { direction: "read", title: "Read by" },
];

interface Group<T> {
  title?: string;
  items: T[];
}

/**
 * Groups the items by the direction of their use. The items with no direction come
 * first, with no heading. A group with no items is left out.
 */
export const groupByDirection = <T>(
  items: T[],
  directionOf: (item: T) => Direction | undefined,
): Group<T>[] =>
  [
    { items: items.filter((item) => directionOf(item) == null) },
    ...HEADINGS.map(({ direction, title }) => ({
      title,
      items: items.filter((item) => directionOf(item) === direction),
    })),
  ].filter(({ items }) => items.length > 0);

// Orders uses by name, then by key, so equal names keep one order.
const USE_ORDER = compare.chain<ResolvedUse>(
  compare.by(({ resource: r }) => r.name, compare.natural),
  compare.by(({ resource: r }) => r.id.key),
);

/** Groups the uses by direction, each group in order of name. */
export const groupResolved = (uses: readonly ResolvedUse[]): Group<ResolvedUse>[] =>
  groupByDirection(uses.toSorted(USE_ORDER), ({ direction }) => direction);

/**
 * Joins each use with its resource. It leaves out a use with none, since a resource can
 * be deleted between the read of the uses and the read of the resources.
 */
export const resolve = (
  uses: readonly Use[],
  resources: readonly resource.Resource[],
): ResolvedUse[] => {
  const byID = new Map(resources.map((r) => [resource.idToString(r.id), r]));
  return uses.flatMap(({ id, direction }) => {
    const r = byID.get(resource.idToString(id));
    return r == null ? [] : [{ resource: r, direction }];
  });
};
