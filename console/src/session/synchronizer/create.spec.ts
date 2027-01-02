// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { record } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Synchronizer } from "@/session/synchronizer";

interface State {
  keys: string[];
}

interface RemoveAction {
  type: "remove";
  payload: string[];
}

const client: Synnax = createTestClient();

const createStore = (keys: string[]) => {
  const dispatched: RemoveAction[] = [];
  const store: Synchronizer.Store<State, RemoveAction> = {
    getState: () => ({ keys }),
    dispatch: (action) => {
      dispatched.push(action);
    },
    subscribe: () => () => {},
  };
  return { store, dispatched };
};

// A remover whose sweep waits on found before it answers.
const createGatedRemover = (found: Promise<record.Keyed<string>[]>) =>
  Synchronizer.createRemover<State, RemoveAction>({
    name: "remover",
    domain: () => ({ onDelete: () => () => {}, retrieve: async () => await found }),
    selectKeys: (state) => state.keys,
    remove: (keys) => ({ type: "remove", payload: keys }),
  }).use();

describe("Synchronizer.createRemover", () => {
  it("should remove the keys that the Core no longer has", async () => {
    const { store, dispatched } = createStore(["a", "b"]);
    const { reconcile } = createGatedRemover(Promise.resolve([{ key: "a" }]));
    await reconcile?.({ client, store, ended: () => false });
    expect(dispatched).toEqual([{ type: "remove", payload: ["b"] }]);
  });

  it("should not remove keys when its pass ends during the sweep", async () => {
    const { store, dispatched } = createStore(["a", "b"]);
    const { promise, resolve } = Promise.withResolvers<record.Keyed<string>[]>();
    const { reconcile } = createGatedRemover(promise);
    let ended = false;
    const swept = reconcile?.({ client, store, ended: () => ended });
    ended = true;
    resolve([]);
    await swept;
    expect(dispatched).toEqual([]);
  });
});
