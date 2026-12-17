// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { errors, unique } from "@synnaxlabs/x";

import type { label } from "@/label";
import type { query } from "@/query";
import type { Key, Status } from "@/status/types.gen";

/** The labels that one edit adds to a status and removes from it. */
export interface LabelEdit {
  added: label.Key[];
  removed: label.Key[];
}

interface Held {
  /** The last status written under the edits, from the Core or from this client. */
  base: Status;
  /** The edits that the base may not hold yet, in the order they were made. */
  edits: LabelEdit[];
  /** The number of edits sent or waiting to send. */
  inFlight: number;
}

const applyEdit = (labels: label.Key[], { added, removed }: LabelEdit): label.Key[] =>
  unique.unique([...labels, ...added]).filter((k) => !removed.includes(k));

const holdsEdit = (labels: label.Key[], { added, removed }: LabelEdit): boolean =>
  added.every((k) => labels.includes(k)) && removed.every((k) => !labels.includes(k));

export interface LabelEditsConfig {
  store: query.Table<Key, Status>;
  cache: query.Cache;
  /** Sends one edit to the Core. */
  send: (key: Key, edit: LabelEdit) => Promise<void>;
}

/**
 * Sends the label edits of each status one at a time, in the order they were made, and
 * shows them in the cache until the Core holds them. A status that the change stream
 * writes while its edits are held is the base that the edits apply to, so an echo of an
 * older edit cannot hide a newer one, and other fields of the status still change.
 */
export class LabelEdits {
  private readonly store: query.Table<Key, Status>;
  private readonly cache: query.Cache;
  private readonly send: (key: Key, edit: LabelEdit) => Promise<void>;
  private readonly held = new Map<Key, Held>();
  private readonly queues = new Map<Key, Promise<void>>();
  private writing = false;

  constructor({ store, cache, send }: LabelEditsConfig) {
    this.store = store;
    this.cache = cache;
    this.send = send;
    store.intercept({
      base: (key) => (this.writing ? undefined : this.held.get(key)?.base),
      apply: (key, value) => this.overlay(key, value),
      keys: () => this.held.keys(),
    });
    store.subscribe((event) => {
      if (event.variant === "delete") this.held.delete(event.key);
    });
    // Echoes sent while the stream is down never arrive.
    cache.onStreamDown(() =>
      [...this.held].forEach(([key, h]) => {
        if (h.inFlight === 0) this.release(key, this.rebuild(h));
      }),
    );
  }

  /**
   * Shows the edit at once, then sends it after the edits made before it on the same
   * status.
   * @throws the error of the send or of onOptimistic, after the edit leaves the cache.
   */
  async edit(
    key: Key,
    edit: LabelEdit,
    onOptimistic?: () => Promise<void> | void,
  ): Promise<void> {
    const h = this.hold(key);
    h?.edits.push(edit);
    if (h != null) {
      h.inFlight++;
      this.show(key, this.rebuild(h));
    }
    try {
      await onOptimistic?.();
      await this.enqueue(key, async () => await this.send(key, edit));
    } catch (e) {
      if (h != null) {
        h.edits.splice(h.edits.indexOf(edit), 1);
        if (this.held.get(key) === h) this.show(key, this.rebuild(h));
      }
      throw errors.fromUnknown(e);
    } finally {
      if (h != null) this.settle(key, h);
    }
  }

  private async enqueue(key: Key, send: () => Promise<void>): Promise<void> {
    const sent = (this.queues.get(key) ?? Promise.resolve()).then(send);
    const queued = sent.then(
      () => undefined,
      () => undefined,
    );
    this.queues.set(key, queued);
    try {
      await sent;
    } finally {
      if (this.queues.get(key) === queued) this.queues.delete(key);
    }
  }

  private hold(key: Key): Held | undefined {
    const current = this.held.get(key);
    if (current != null) return current;
    const base = this.store.get(key);
    if (base == null) return undefined;
    const h: Held = { base, edits: [], inFlight: 0 };
    this.held.set(key, h);
    return h;
  }

  private settle(key: Key, h: Held): void {
    h.inFlight--;
    // The status was deleted while the edit was in flight.
    if (this.held.get(key) !== h || h.inFlight > 0) return;
    const last = h.edits.at(-1);
    // Every edit failed: show what the Core holds.
    if (last == null) return this.release(key, h.base);
    // The Core holds the last edit, so it holds the ones before it.
    if (holdsEdit(h.base.labels, last)) return this.release(key, h.base);
    // No echo arrives without the stream, so the status shows the edits until a fetch.
    if (!this.cache.live) return this.release(key, this.rebuild(h));
    this.show(key, this.rebuild(h));
  }

  private overlay(key: Key, value: Status): Status {
    const h = this.held.get(key);
    if (h == null || this.writing) return value;
    h.base = value;
    const last = h.edits.at(-1);
    if (h.inFlight === 0 && last != null && holdsEdit(value.labels, last)) {
      this.held.delete(key);
      return value;
    }
    return this.rebuild(h);
  }

  private rebuild(h: Held): Status {
    const labels = h.edits.reduce(applyEdit, h.base.labels);
    return labels === h.base.labels ? h.base : { ...h.base, labels };
  }

  private release(key: Key, value: Status): void {
    this.held.delete(key);
    this.show(key, value);
  }

  private show(key: Key, value: Status): void {
    // A deleted status stays deleted.
    if (this.store.get(key) == null) return;
    this.writing = true;
    try {
      this.store.set(key, value);
    } finally {
      this.writing = false;
    }
  }
}
