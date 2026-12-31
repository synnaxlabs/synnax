// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type query, resource, type Synnax } from "@synnaxlabs/client";
import type { destructor, record } from "@synnaxlabs/x";

import { CoreScope } from "@/platform/core-scope";
import { Store } from "@/platform/tree/store";
import type { Place, Resource } from "@/platform/tree/types";

/** What a child list of a tree node holds now. */
export interface Window {
  /** The listed resources, in name order. */
  resources: Resource[];
  /** Whether more resources match past the last one listed. */
  more: boolean;
}

/** A live list holding some of the children of a tree node, in name order. */
export interface Source {
  /** Fetches the list. The window reaches onChange handlers too. */
  retrieve: () => Promise<Window>;
  /** Fetches the next page of the list. The window reaches onChange handlers. */
  more: () => Promise<void>;
  /** Fetches every resource that the list matches in one request. Leaves the window. */
  retrieveAll: () => Promise<Resource[]>;
  /** Returns the window, or undefined before the list is fetched. */
  getCached: () => Window | undefined;
  /**
   * Calls the handler each time the window changes, with undefined once the window is
   * discarded.
   */
  onChange: (handler: (window: Window | undefined) => void) => destructor.Destructor;
}

export interface ChildrenProps {
  client: Synnax;
  /** The node to list the children of. */
  id: resource.ID;
  /** The root of the tree. Its type names the scope of the tree. */
  root: resource.ID;
}

/** Returns the sources that together list the children of a node. */
export interface Children {
  (props: ChildrenProps): Source[];
}

interface NameOrder {
  order: { field: "name" };
}

const NAME_ORDER: NameOrder["order"] = { field: "name" };

/** The most children that a list fetches at a time. */
const PAGE_SIZE = 1000;

/** A typed client that retrieves the records that queries match and lists them live. */
export interface Retriever<Q, D extends record.Keyed<record.Key>> {
  retrieve: (query: Q) => Promise<D[]>;
  watch: (query: Q & NameOrder & { limit?: number }) => query.list.List<D, unknown>;
}

export interface CreateSourceOptions {
  /**
   * Whether the list fetches one page at a time. Off for children that show by place,
   * since pages come in name order. Defaults to true.
   */
  paged?: boolean;
  /** Changes the listed resources together, such as to line up their places. */
  arrange?: (resources: Resource[]) => Resource[];
}

/** Builds a source that lists the records a typed client matches for the query. */
export const createSource = <Q, D extends record.Keyed<record.Key>>(
  retriever: Retriever<Q, D>,
  q: Q,
  toResource: (record: D) => Resource,
  { paged = true, arrange = (resources) => resources }: CreateSourceOptions = {},
): Source => {
  const list = retriever.watch({
    ...q,
    order: NAME_ORDER,
    ...(paged && { limit: PAGE_SIZE }),
  });
  // A record keeps its identity until it changes, so a row reads the same resource
  // until then.
  const resources = new WeakMap<D, Resource>();
  const convert = (record: D): Resource => {
    let res = resources.get(record);
    if (res == null) {
      res = toResource(record);
      resources.set(record, res);
    }
    return res;
  };
  let held: { from: query.list.Window<D, unknown>; window: Window } | undefined;
  const toWindow = (from: query.list.Window<D, unknown>): Window => {
    if (held?.from !== from)
      held = {
        from,
        window: {
          resources: arrange(from.records.map(convert)),
          more: from.end != null,
        },
      };
    return held.window;
  };
  return {
    retrieve: async () => toWindow(await list.retrieve()),
    more: async () => {
      await list.more(PAGE_SIZE);
    },
    retrieveAll: async () => (await retriever.retrieve(q)).map(convert),
    getCached: () => {
      const cached = list.getCached();
      return cached == null ? undefined : toWindow(cached);
    },
    onChange: (handler) =>
      list.onChange((window) => handler(window == null ? undefined : toWindow(window))),
  };
};

/** Returns a function that shows a typed record of the type as a tree resource. */
export const toResource =
  (type: resource.Type) =>
  <D extends record.KeyedNamed<record.Key>>(record: D): Resource => {
    const id: resource.ID = { type, key: String(record.key) };
    return { key: resource.idToString(id), id, name: record.name };
  };

/** Returns the resource as it shows under one of its parents, at its place there. */
export const placeIn = (
  parent: resource.ID,
  res: Resource,
  place: Place,
): Resource => ({
  ...res,
  key: Store.createPlacedKey(parent, res.id),
  place,
});

/** Returns the source with the keys of its resources on a linked Core. */
export const fromCore = (core: string, source: Source): Source => {
  const resources = new WeakMap<Resource, Resource>();
  const windows = new WeakMap<Window, Window>();
  const convert = (r: Resource): Resource => {
    let converted = resources.get(r);
    if (converted == null) {
      converted = { ...r, key: CoreScope.createKey(core, r.key) };
      resources.set(r, converted);
    }
    return converted;
  };
  const convertWindow = (w: Window): Window => {
    let converted = windows.get(w);
    if (converted == null) {
      converted = { ...w, resources: w.resources.map(convert) };
      windows.set(w, converted);
    }
    return converted;
  };
  return {
    retrieve: async () => convertWindow(await source.retrieve()),
    more: source.more,
    retrieveAll: async () => (await source.retrieveAll()).map(convert),
    getCached: () => {
      const cached = source.getCached();
      return cached == null ? undefined : convertWindow(cached);
    },
    onChange: (handler) =>
      source.onChange((w) => handler(w == null ? undefined : convertWindow(w))),
  };
};
