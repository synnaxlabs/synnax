// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

class Lock {
  private tail: Promise<void> = Promise.resolve();
  private holders = 0;

  /**
   * Waits for the lock in FIFO order.
   * @returns a function that releases the lock. Calls after the first do nothing.
   */
  async acquire(): Promise<() => void> {
    this.holders++;
    const prev = this.tail;
    const { promise, resolve } = Promise.withResolvers<void>();
    this.tail = promise;
    let released = false;
    await prev;
    return () => {
      if (released) return;
      released = true;
      this.holders--;
      resolve();
    };
  }

  /**
   * Runs fn while it holds the lock, and releases the lock when fn settles.
   * @returns the value of fn.
   */
  async runExclusive<T>(fn: () => T | Promise<T>): Promise<T> {
    const release = await this.acquire();
    try {
      return await fn();
    } finally {
      release();
    }
  }

  /** @returns true if a caller holds the lock or waits for it. */
  isLocked(): boolean {
    return this.holders > 0;
  }
}

export type Mutex<G> = G & Lock;

export const createMutex = <G extends object>(guard: G): Mutex<G> =>
  Object.assign(new Lock(), guard);
