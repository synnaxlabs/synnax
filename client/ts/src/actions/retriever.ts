// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type destructor, type record } from "@synnaxlabs/x";
import type { z } from "zod";

import type {
  Controller,
  Domain,
  Options,
  PrepareHandler,
  Transaction,
} from "@/actions/controller";
import { query } from "@/query";

/**
 * Retriever retrieves records that a client edits through actions, and gives each
 * record its own undo and redo stacks.
 */
export abstract class Retriever<
  Z extends z.ZodType<query.Params>,
  K extends record.Key,
  V extends query.Keyed<K>,
  A,
  SingleInput = { key: K },
  SingleQuery extends query.Params = K,
>
  extends query.Retriever<Z, K, V, V, SingleInput, SingleQuery>
  implements Domain<K, V, A>
{
  protected readonly dispatcher: Controller<K, V, A>;

  constructor(
    cache: query.Cache,
    dispatcher: Controller<K, V, A>,
    params: query.RetrieverParams<Z, K, V, V, SingleInput, SingleQuery>,
  ) {
    super(cache, params);
    this.dispatcher = dispatcher;
  }

  /**
   * Applies actions to the cached record and sends them to the Core, recording an
   * undoable entry unless `opts.unrecorded` is true. Rolls back the local apply and
   * rethrows on send failure.
   * @throws {NotCachedError} if the record is not cached, before any change.
   */
  async dispatch(key: K, actions: A | A[], opts: Options<V, A> = {}): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions), opts);
  }

  /**
   * Reverts the most recent undoable entry of the record. Returns false when nothing is
   * undoable.
   */
  async undo(key: K): Promise<boolean> {
    return await this.dispatcher.undo(key);
  }

  /**
   * Re-applies the most recently undone entry of the record. Returns false when nothing
   * is redoable.
   */
  async redo(key: K): Promise<boolean> {
    return await this.dispatcher.redo(key);
  }

  /**
   * Calls handler with the record that a large edit from another client makes, before
   * the cache holds it. A view can then do its slow reads of the record ahead of the
   * change. Until the handler resolves, the cache applies no streamed change to any
   * record, so the handler must finish soon. If it fails, the cache reports the error,
   * and the edit still applies. Small edits do not call it, and neither does an edit
   * that arrives while this client has an unconfirmed edit of the record. Returns a
   * destructor that unsubscribes.
   * @internal
   */
  onPrepare(handler: PrepareHandler<V>, key: K): destructor.Destructor {
    return this.dispatcher.onPrepare(handler, key);
  }

  /** Whether the record has a live undo entry. */
  hasUndo(key: K): boolean {
    return this.dispatcher.hasUndo(key);
  }

  /** Whether the record has a live redo entry. */
  hasRedo(key: K): boolean {
    return this.dispatcher.hasRedo(key);
  }

  /**
   * Subscribes to changes in the undo and redo stacks of the record. The callback runs
   * before the cached record changes. Returns a destructor that unsubscribes.
   */
  onUndoStateChange(callback: () => void, key?: K): destructor.Destructor {
    return this.dispatcher.onUndoStateChange(callback, key);
  }

  /**
   * Subscribes to the edits that this client makes to the record: a dispatch, or an add
   * to a transaction. The callback gets the actions that the edit applied, once the
   * cached record holds them. An undo, a redo, an unrecorded or refused dispatch, and a
   * change from another writer are not edits. Returns a destructor that unsubscribes.
   * @internal
   */
  onEdit(callback: (actions: A[]) => void, key: K): destructor.Destructor {
    return this.dispatcher.onEdit(callback, key);
  }

  /**
   * Stages actions committed atomically as one undoable entry.
   * @throws {NotCachedError} if the record is not cached.
   */
  beginTransaction(key: K, kind?: string): Transaction<A> {
    return this.dispatcher.transaction(key, kind);
  }
}
