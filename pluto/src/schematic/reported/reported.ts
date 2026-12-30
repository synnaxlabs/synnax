// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep, observe } from "@synnaxlabs/x";

/** Store holds what each symbol reports about its own drawing, by the key of its node,
 * for the lines of the schematic to read. */
export interface Store<T> {
  subscribe: (onChange: () => void) => () => void;
  get: () => ReadonlyMap<string, T>;
  /** set takes the report of a node, and notifies when it changed. */
  set: (node: string, report: T) => void;
  delete: (node: string) => void;
}

/** createStore creates an empty store. */
export const createStore = <T>(): Store<T> => {
  let current = new Map<string, T>();
  const listeners = new observe.Observer<void>();
  const publish = (next: Map<string, T>): void => {
    current = next;
    listeners.notify();
  };
  return {
    subscribe: (onChange) => listeners.onChange(onChange),
    get: () => current,
    set: (node, report) => {
      if (deep.equal(current.get(node), report)) return;
      publish(new Map(current).set(node, report));
    },
    delete: (node) => {
      if (!current.has(node)) return;
      const next = new Map(current);
      next.delete(node);
      publish(next);
    },
  };
};
