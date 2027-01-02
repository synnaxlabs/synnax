// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, destructor } from "@synnaxlabs/x";

import type { Table } from "@/query/table";

export interface OptimisticParams<R> {
  /**
   * Rollbacks for the already-applied optimistic cache changes, run in
   * reverse order when commit fails.
   */
  rollbacks: destructor.Destructor[];
  /**
   * Notified after the rollbacks are captured and before commit runs. Value-bearing
   * writes close over their optimistic value: `() => opts.onOptimistic?.(value)`.
   */
  onOptimistic?: () => Promise<void> | void;
  /** The network send. Its result is returned when it succeeds. */
  commit: () => Promise<R>;
}

/**
 * Runs an optimistic write. When commit or `onOptimistic` fails the rollbacks
 * run and the error rethrows; on success the cache keeps the optimistic state.
 */
export const optimistic = async <R>({
  rollbacks,
  onOptimistic,
  commit,
}: OptimisticParams<R>): Promise<R> => {
  const rollback = new destructor.Chain();
  rollback.add(...rollbacks);
  return await rollback.guard(async () => {
    await onOptimistic?.();
    return await commit();
  });
};

/** A table whose writes can run again after the Core commits them. */
export type Rewritable = Pick<Table<never, never>, "track" | "rewrite">;

export interface OptimisticWriteParams<R> extends Omit<
  OptimisticParams<R>,
  "rollbacks"
> {
  /** The table that write changes. */
  table: Rewritable;
  /** Changes the table and returns a rollback. Runs before the commit and after it. */
  write: () => destructor.Destructor;
}

/**
 * Runs an optimistic write of one table, and writes again after the commit succeeds,
 * since a fetch that read the Core before the commit can have replaced the first write.
 * The second write keeps a change or delete that came in the meantime. When commit or
 * `onOptimistic` fails the write rolls back and the error rethrows.
 */
export const optimisticWrite = async <R>({
  table,
  write,
  ...params
}: OptimisticWriteParams<R>): Promise<R> => {
  const rollback = write();
  return await table.track(async (since) => {
    const res = await optimistic({ ...params, rollbacks: [rollback] });
    table.rewrite(since, write);
    return res;
  });
};

export interface OptimisticDeleteParams<K, R> {
  /** The table that holds the records to delete. */
  table: { delete: (keys: K[]) => destructor.Destructor };
  /** The keys of the records to delete. */
  keys: K | K[];
  /** Notified after the records leave the table and before commit runs. */
  onOptimistic?: () => Promise<void> | void;
  /** The network send, with the keys as a list. */
  commit: (keys: K[]) => Promise<R>;
}

/**
 * Runs an optimistic delete. The records leave the table before commit runs, and again
 * after it succeeds. When commit or `onOptimistic` fails the records come back and the
 * error rethrows.
 */
export const optimisticDelete = async <K, R>({
  table,
  keys,
  onOptimistic,
  commit,
}: OptimisticDeleteParams<K, R>): Promise<R> => {
  const keysArr = array.toArray(keys);
  const res = await optimistic({
    rollbacks: [table.delete(keysArr)],
    onOptimistic,
    commit: async () => await commit(keysArr),
  });
  table.delete(keysArr);
  return res;
};
