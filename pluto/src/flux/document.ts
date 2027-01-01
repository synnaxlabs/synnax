// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type actions,
  DisconnectedError,
  PathError,
  query,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import {
  array,
  deep,
  type destructor,
  patch,
  type record,
  strings,
  TimeSpan,
  zod,
} from "@synnaxlabs/x";
import { type RefObject, useEffect, useState } from "react";
import type { z } from "zod";

import { Synnax } from "@/synnax";

/** A document that a document form edits, which the user knows by its name. */
export type Document = query.Data & { name: string };

/**
 * The part of a domain client that a document form reads and edits through. Action is
 * the domain's own action, which can hold more than path actions.
 */
export interface DocumentDomain<
  Key extends record.Key,
  Doc extends Document,
  Action = patch.Action,
> {
  watch: (key: Key) => query.Live<Doc>;
  /**
   * Begins a transaction of actions on the cached document, with camelCase keys.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction: (key: Key) => actions.Transaction<patch.Action | Action>;
}

/** Names the document that a document form edits. */
export interface DocumentQuery<Key extends record.Key> {
  key: Key;
}

/** How long a field holds its edits before it sends them as one dispatch. */
const COALESCE_WINDOW = TimeSpan.milliseconds(200);

/** The value that an edit writes at a path. */
interface Write {
  /** The path of the value, naming each list entry by its key. */
  path: string[];
  /** The action that writes the value, in the document's paths. */
  action: patch.Action;
  value: unknown;
  /** Whether the value passes its field schema. */
  valid: boolean;
}

/** The edits to one field that have not been sent. */
interface Edit {
  tx: actions.Transaction<patch.Action>;
  /** What the edit writes at each path. */
  writes: Map<string, Write>;
  /** The values when the edit began, which show none of its writes. */
  from: unknown;
  timer?: ReturnType<typeof setTimeout>;
}

/** Where a form path lands in the document. */
interface Target {
  /** The path of an action, naming each list entry by its key. */
  path: string[];
  /** The value at the path. */
  node: unknown;
  /**
   * The rest of the form path, below a list of entries without keys. Such a list is set
   * whole.
   */
  rest: string;
}

const isEntry = (value: unknown): value is record.Keyed<string> =>
  value != null &&
  typeof value === "object" &&
  typeof (value as record.Unknown).key === "string";

const hasKey = (schema: z.core.$ZodType): boolean => {
  const def = zod.unwrap(schema)._zod.def as z.core.$ZodTypeDef & record.Unknown;
  if (def.type === "object") return "key" in (def.shape as record.Unknown);
  if (def.type === "union") return (def.options as z.core.$ZodType[]).every(hasKey);
  return false;
};

// The schema decides, since an empty keyed list holds no entry to show its keys.
const isKeyedList = (schema: z.ZodType, formPath: string, values: unknown): boolean => {
  const list = zod.getFieldSchema(schema, formPath, { optional: true, values });
  if (list == null) return false;
  const def = zod.unwrap(list)._zod.def as z.core.$ZodTypeDef & record.Unknown;
  return def.type === "array" && hasKey(def.element as z.core.$ZodType);
};

interface Step {
  value: unknown;
  /** The index of the first part after the step. */
  end: number;
}

// The child of the node that the parts from the start reach in one step of
// `deep.resolve`, which takes the longest run of parts that names a child.
const stepFrom = (node: unknown, parts: string[], start: number): Step | null => {
  for (let end = parts.length; end > start; end--) {
    const found = deep.resolve(node, parts.slice(start, end).join(deep.SEPARATOR));
    if (found != null && found.parent === node) return { value: found.value, end };
  }
  return null;
};

/**
 * Finds where a form path lands in the values.
 *
 * @returns null when the path goes through a keyed list entry that is not there, as
 * when another client removed it.
 */
const locate = (
  schema: z.ZodType,
  values: unknown,
  formPath: string,
): Target | null => {
  const parts = formPath.split(deep.SEPARATOR);
  const path: string[] = [];
  let node = values;
  let i = 0;
  while (i < parts.length) {
    const step = stepFrom(node, parts, i);
    if (Array.isArray(node)) {
      if (step != null && isEntry(step.value)) {
        path.push(step.value.key);
        node = step.value;
        i = step.end;
        continue;
      }
      if (isKeyedList(schema, parts.slice(0, i).join(deep.SEPARATOR), values))
        return null;
      return { path, node, rest: parts.slice(i).join(deep.SEPARATOR) };
    }
    if (step == null) break;
    path.push(parts.slice(i, step.end).join(deep.SEPARATOR));
    node = step.value;
    i = step.end;
  }
  if (i < parts.length) {
    path.push(...parts.slice(i));
    node = undefined;
  }
  return { path, node, rest: "" };
};

/**
 * Finds the path in the values that a path naming list entries by key reaches. A key
 * can read as an index, so a path in keys must not reach the values directly.
 *
 * @returns null when a list holds no entry with the key.
 */
const valuePath = (values: unknown, path: string[]): string | null => {
  const parts: string[] = [];
  let node = values;
  for (const name of path) {
    if (Array.isArray(node)) {
      const i = node.findIndex((entry) => isEntry(entry) && entry.key === name);
      if (i === -1) return null;
      parts.push(String(i));
      node = node[i];
      continue;
    }
    parts.push(name);
    node = deep.resolve(node, name)?.value;
  }
  return parts.join(deep.SEPARATOR);
};

/** @returns the value at a path that names list entries by key, if one is there. */
const resolveByKey = (values: unknown, path: string[]): deep.Resolved | null => {
  const at = valuePath(values, path);
  return at == null ? null : deep.resolve(values, at);
};

const overlaps = (a: string, b: string): boolean =>
  deep.pathsMatch(a, b) || deep.pathsMatch(b, a);

/** Fields that a rule joins, so the values of all of them decide if one can save. */
export interface LinkedFields<V> {
  /** The path of each field. */
  paths: string[];
  /** The rule, as a check of the values of the form. */
  check: (ctx: z.core.ParsePayload<V>) => void;
}

interface StoreParams<
  Key extends record.Key,
  Doc extends Document,
  Query extends DocumentQuery<Key>,
  V,
> {
  client: Client;
  query: Query;
  domain: DocumentDomain<Key, Doc>;
  schema: z.ZodType;
  linked: LinkedFields<V>[];
  toValues: (doc: Doc, query: Query) => V | undefined;
  /** The path of the edited part in the document. */
  path: string[];
  onError: (error: unknown) => void;
  /** Holds what each send waits for, read when the send starts. */
  beforeSend: RefObject<(() => Promise<unknown>) | undefined>;
}

/**
 * A form store over a document in the client cache. A write applies to the cached
 * document at once and reaches the Core as a path action. Writes to one field coalesce
 * into one dispatch, and a field whose value fails its schema holds its edits until the
 * value passes. The writes to linked fields coalesce into one dispatch too, which waits
 * until their values pass the rule that links them. A batch and a list edit send at
 * once, and the Core checks their values. A write of the whole form is a write to each
 * field it changes. Sends run in order, so the Core applies edits in the order they
 * were made.
 */
class DocumentStore<
  Key extends record.Key,
  Doc extends Document,
  Query extends DocumentQuery<Key>,
  V,
> implements Form.Store<V> {
  readonly client: Client;
  readonly query: Query;
  private readonly key: Key;
  private readonly params: StoreParams<Key, Doc, Query, V>;
  /** The cached document the values show, undefined while none is cached. */
  private doc?: Doc;
  private values: V;
  /** Whether the document left the cache or no longer holds the edited part. */
  private removed = false;
  private readonly edits: Edit[] = [];
  private batched: {
    tx: actions.Transaction<patch.Action>;
    failed: Set<Edit>;
  } | null = null;
  private readonly inFlight = new Set<Promise<boolean>>();
  /** The echo waits of the transactions that the store committed. */
  private readonly unsettled = new Set<Promise<void>>();
  /** Settles once the last send has waited for beforeSend. */
  private waited: Promise<unknown> = Promise.resolve();

  constructor(params: StoreParams<Key, Doc, Query, V>) {
    this.params = params;
    this.client = params.client;
    this.query = params.query;
    this.key = params.query.key;
    const cached = params.domain.watch(this.key).getCached();
    if (!query.isLive(cached)) throw new Error(`Document ${this.key} is not cached`);
    const values = params.toValues(cached, this.query);
    if (values === undefined)
      throw new Error(`Document ${this.key} holds nothing at ${params.path.join(".")}`);
    this.doc = cached;
    this.values = values;
  }

  get = (): V => {
    const cached = this.params.domain.watch(this.key).getCached();
    // A document that left the cache, as on a delete, or one whose edited part another
    // client removed, keeps its last values and takes no edits.
    if (!query.isLive(cached)) {
      this.doc = undefined;
      this.removed = true;
    } else if (cached !== this.doc) {
      this.doc = cached;
      const next = this.params.toValues(cached, this.query);
      this.removed = next === undefined;
      // Unchanged values keep their identity, so a change re-renders only the fields it
      // reaches, even when a create replaces the whole document.
      if (next !== undefined) this.values = deep.reuse(this.values, next);
    }
    return this.values;
  };

  set = (formPath: string, value: unknown): void => {
    if (formPath === "") {
      this.setChanged(value);
      return;
    }
    const values = this.get();
    const target = locate(this.params.schema, values, formPath);
    if (target == null || this.dropFailed([target.path])[0]) return;
    const { schema } = this.params;
    // The value can change the union member that holds the field, as a variant does. A
    // value that picks no member fails against the member before the write.
    const next = deep.copy(values);
    deep.set(next, formPath, value);
    const field =
      zod.getFieldSchema(schema, formPath, { optional: true, values: next }) ??
      zod.getFieldSchema(schema, formPath, { optional: true, values });
    const valid = field == null || field.safeParse(value).success;
    let whole = value;
    if (target.rest !== "") {
      whole = deep.copy(target.node);
      deep.set(whole, target.rest, value);
    }
    if (deep.equal(whole, target.node)) return;
    this.write(target.path, whole, valid);
  };

  remove = (formPath: string): void => {
    const values = this.get();
    const target = locate(this.params.schema, values, formPath);
    if (target == null || target.path.length === 0) return;
    const guards = patch.guards(this.params.schema, target.path, values);
    if (target.rest !== "") {
      const whole = deep.copy(target.node);
      deep.remove(whole, target.rest);
      this.dispatch({ type: "set", set: { path: target.path, value: whole, guards } });
      return;
    }
    const path = target.path.slice(0, -1);
    const key = target.path[target.path.length - 1];
    this.dispatch({ type: "remove", remove: { path, key, guards } });
  };

  insert = <E extends Form.Entry>(formPath: string, value: E, after?: string): void => {
    const values = this.get();
    const path = this.locateList(values, formPath);
    if (path == null) return;
    const guards = patch.guards(this.params.schema, path, values);
    this.dispatch({ type: "insert", insert: { path, value, after, guards } });
  };

  move = (formPath: string, key: string, after?: string): void => {
    const values = this.get();
    const path = this.locateList(values, formPath);
    if (path == null) return;
    const guards = patch.guards(this.params.schema, path, values);
    this.dispatch({ type: "move", move: { path, key, after, guards } });
  };

  batch = (fn: () => void): void => {
    if (this.batched != null) {
      fn();
      return;
    }
    // Keep failed paths for the whole batch. The first matching setter removes the edit
    // and reports the error.
    const failed = new Set(this.edits.filter((edit) => edit.tx.error?.() != null));
    void this.takeValid(failed);
    if (this.removed) {
      fn();
      return;
    }
    const tx = this.params.domain.beginTransaction(this.key);
    this.batched = { tx, failed };
    try {
      fn();
    } finally {
      this.batched = null;
      this.dropReplaced(failed);
      void this.send(tx);
    }
  };

  onChange = (callback: () => void): destructor.Destructor =>
    this.params.domain.watch(this.key).onChange(() => callback());

  /**
   * Sends every edit the store holds, and waits for the sends already in flight.
   * @returns false when a field holds a value that fails its schema, which stays
   * unsent, or when one of those sends failed.
   */
  async flush(): Promise<boolean> {
    const sends = [...this.inFlight, ...this.takeValid()];
    const held = this.edits.length > 0;
    const sent = await Promise.all(sends);
    return !held && sent.every(Boolean);
  }

  /**
   * Resolves once the Core echoed each edit that the store sent. See
   * {@link actions.Transaction.settled} for when it resolves without an echo.
   */
  async settled(): Promise<void> {
    await Promise.all(this.unsettled);
  }

  /**
   * @returns the values without each edit the store holds because a value fails its
   * schema. Every other edit sends, so these are the values the Core will hold.
   */
  savable(): V {
    const values = this.get();
    const held = this.edits.filter((edit) => this.isHeld(edit));
    if (held.length === 0) return values;
    const next = deep.copy(values);
    for (const edit of held)
      for (const { path } of edit.writes.values()) {
        const at = valuePath(next, path);
        if (at == null || !deep.canSet(next, at)) continue;
        const before = resolveByKey(edit.from, path);
        if (before == null) deep.remove(next, at);
        else deep.set(next, at, before.value);
      }
    return next;
  }

  /** Sends every valid edit and drops every invalid one. The store stays usable. */
  close(): void {
    void this.takeValid();
    for (const edit of this.edits.splice(0)) edit.tx.abort();
  }

  private setChanged(next: unknown): void {
    const actions = patch.diff(this.params.schema, this.get(), next);
    const failed = this.dropFailed(actions.map(patch.pathOf));
    for (const [i, action] of actions.entries()) {
      if (failed[i]) continue;
      // A change of union member at the root has no field to write.
      if (action.type === "set" && action.set.path.length > 0)
        this.setPath(action.set.path, action.set.value);
      else this.dispatch(action);
    }
  }

  /** Writes the value at a path whose segments into a list name entry keys. */
  private setPath(path: string[], value: unknown): void {
    const field = zod.getFieldSchema(this.params.schema, path, {
      optional: true,
      values: this.get(),
    });
    this.write(path, value, field == null || field.safeParse(value).success);
  }

  // Check before an input can write through a removed parent or replace the failed
  // transaction.
  private dropFailed(paths: string[][]): boolean[] {
    const dropped: boolean[] = [];
    const failures: Error[] = [];
    for (const edit of this.batched?.failed ?? [...this.edits]) {
      const error = edit.tx.error?.();
      if (error == null) continue;
      const writes = [...edit.writes.keys()];
      let affected = false;
      for (const [j, path] of paths.entries()) {
        const at = path.join(deep.SEPARATOR);
        if (!writes.some((p) => overlaps(p, at))) continue;
        dropped[j] = true;
        affected = true;
      }
      if (!affected) continue;
      const i = this.edits.indexOf(edit);
      if (i === -1) continue;
      clearTimeout(edit.timer);
      this.edits.splice(i, 1);
      failures.push(error);
    }
    for (const failure of failures) this.params.onError(failure);
    return dropped;
  }

  private locateList(values: V, formPath: string): string[] | null {
    const target = locate(this.params.schema, values, formPath);
    if (target == null) return null;
    if (target.rest !== "")
      throw new Error(`${formPath} is inside a list of entries without keys`);
    return target.path;
  }

  private write(path: string[], value: unknown, valid: boolean): void {
    if (this.removed) return;
    if (this.batched != null) {
      this.batched.tx.add(this.setAction(path, value));
      return;
    }
    const at = path.join(deep.SEPARATOR);
    let edit = this.edits.find((e) =>
      [...e.writes.keys()].some((p) => overlaps(p, at) || this.areLinked(p, at)),
    );
    if (edit == null) {
      edit = {
        tx: this.params.domain.beginTransaction(this.key),
        writes: new Map(),
        from: this.get(),
      };
      this.edits.push(edit);
    }
    // A write replaces every earlier write below its path.
    const replaced = [...edit.writes.keys()].filter((p) => deep.pathsMatch(p, at));
    if (replaced.length > 0) {
      // The Core applies each action of a dispatch, so a replaced value that fails its
      // schema would fail the dispatch.
      for (const p of replaced) edit.writes.delete(p);
      // The edit leaves the store until it holds an open transaction again, so a throw
      // drops it.
      const i = this.edits.indexOf(edit);
      this.edits.splice(i, 1);
      clearTimeout(edit.timer);
      edit.tx.abort();
      edit.tx = this.params.domain.beginTransaction(this.key);
      edit.tx.add([...edit.writes.values()].map(({ action }) => action));
      this.edits.splice(i, 0, edit);
    }
    // The guards read the document without the replaced writes.
    const action = this.setAction(path, value);
    edit.writes.set(at, { path, action, value, valid });
    edit.tx.add(action);
    clearTimeout(edit.timer);
    const scheduled = edit;
    edit.timer = setTimeout(
      () => void this.take(scheduled),
      COALESCE_WINDOW.milliseconds,
    );
  }

  /** @returns the action that sets the value at path, guarded on the shown document. */
  private setAction(path: string[], value: unknown): patch.Action {
    const guards = patch.guards(this.params.schema, path, this.get());
    return patch.prefix(
      { type: "set", set: { path, value, guards } },
      this.params.path,
    );
  }

  /** Sends the field's edits right after the edits before them. */
  private dispatch(action: patch.Action): void {
    if (this.removed) return;
    const prefixed = patch.prefix(action, this.params.path);
    if (this.batched != null) {
      this.batched.tx.add(prefixed);
      return;
    }
    void this.takeValid();
    const tx = this.params.domain.beginTransaction(this.key);
    tx.add(prefixed);
    this.dropReplaced();
    void this.send(tx);
  }

  /** Queues each valid edit except those held for the batch. */
  private takeValid(held?: Set<Edit>): Promise<boolean>[] {
    const sends = [...this.edits].flatMap((edit) =>
      held?.has(edit) ? [] : (this.take(edit) ?? []),
    );
    this.dropReplaced(held);
    return sends;
  }

  /**
   * Aborts each held edit whose value the document no longer shows, as when a batch
   * replaced the value or another client removed its entry. Such an edit has nothing
   * left to correct, and it would write over the newer value once it sends.
   */
  private dropReplaced(held?: Set<Edit>): void {
    const values = this.get();
    for (const edit of [...this.edits]) {
      if (held?.has(edit)) continue;
      const shown = [...edit.writes.values()].some(
        (write) =>
          this.blocks(write) &&
          deep.equal(resolveByKey(values, write.path)?.value ?? null, write.value),
      );
      if (shown && !this.removed) continue;
      clearTimeout(edit.timer);
      this.edits.splice(this.edits.indexOf(edit), 1);
      edit.tx.abort();
    }
  }

  private areLinked(a: string, b: string): boolean {
    return this.params.linked.some(
      ({ paths }) =>
        paths.some((p) => overlaps(p, a)) && paths.some((p) => overlaps(p, b)),
    );
  }

  /** @returns whether the write holds its edit back from a send. */
  private blocks({ path, valid }: Write): boolean {
    if (!valid) return true;
    const at = path.join(deep.SEPARATOR);
    return this.params.linked.some(({ paths, check }) => {
      if (!paths.some((p) => overlaps(p, at))) return false;
      const payload: z.core.ParsePayload<V> = { value: this.get(), issues: [] };
      check(payload);
      return payload.issues.length > 0;
    });
  }

  private isHeld(edit: Edit): boolean {
    return [...edit.writes.values()].some((write) => this.blocks(write));
  }

  /**
   * Takes the edit out of the store and queues its send, unless it holds a value that
   * fails its schema or a rule of its linked fields.
   * @returns the queued send, or null when the edit stays.
   */
  private take(edit: Edit): Promise<boolean> | null {
    clearTimeout(edit.timer);
    if (this.isHeld(edit)) return null;
    this.edits.splice(this.edits.indexOf(edit), 1);
    return this.send(edit.tx);
  }

  /** @returns false when the send failed. A transaction with nothing to send passes. */
  private async send(tx: actions.Transaction<patch.Action>): Promise<boolean> {
    const sent = this.commit(tx);
    this.inFlight.add(sent);
    try {
      return await sent;
    } finally {
      this.inFlight.delete(sent);
    }
  }

  private async commit(tx: actions.Transaction<patch.Action>): Promise<boolean> {
    const beforeSend = this.params.beforeSend.current;
    // Each wait starts after the one before, so the sends still commit in order. The
    // send that owns a wait reports its rejection, so the chain drops it.
    const waited = beforeSend == null ? null : this.waited.then(beforeSend);
    if (waited != null) this.waited = waited.catch(() => undefined);
    try {
      await waited;
    } catch (e) {
      tx.abort();
      this.params.onError(e);
      return false;
    }
    try {
      await tx.commit();
    } catch (e) {
      this.params.onError(e);
      return false;
    }
    const settled = tx.settled();
    this.unsettled.add(settled);
    void settled.then(() => this.unsettled.delete(settled));
    return true;
  }
}

export interface CreateDocumentFormParams<
  Key extends record.Key,
  Doc extends Document,
  Schema extends z.ZodType,
  Query extends DocumentQuery<Key>,
  Action = patch.Action,
> {
  name: string;
  /**
   * The form's schema. A field write outside a batch waits until its value passes its
   * field schema, and the discriminated unions of a path decide the guards of its
   * action.
   */
  schema: Schema;
  /**
   * The fields that rules join. A write to one of them outside a batch waits until the
   * values pass the rule, and then sends with the writes to the others.
   */
  linked?: LinkedFields<z.infer<Schema>>[];
  domain: (client: Client) => DocumentDomain<Key, Doc, Action>;
  /** Suspends until the document is cached. */
  useEnsure: (query: DocumentQuery<Key>) => void;
  /**
   * Projects the edited part of the document onto the form's values. Each field keeps
   * its path in that part.
   * @returns undefined when the document no longer holds the part, as when another
   * client removed it. The form then keeps its last values and takes no edits.
   */
  toValues: (doc: Doc, query: Query) => z.infer<Schema> | undefined;
  /**
   * The path of the edited part in the document, such as the key of one entry in a map.
   * The form edits the whole document when omitted.
   */
  pathOf?: (query: Query) => string[];
  /**
   * Rewrites the actions of each edit against the cached document before they apply,
   * as the domain's dispatch does, so an edit in the form and the same edit made
   * elsewhere change the document alike. The actions it adds take the same undo step.
   */
  preprocess?: actions.Preprocess<Doc, patch.Action | Action>;
}

export interface UseDocumentFormParams<Query> extends Pick<
  Form.UseParams<z.ZodType>,
  "mode" | "onHasTouched"
> {
  query: Query;
  /**
   * Runs before each send, which waits for it to settle and fails if it rejects. A
   * form passes it when the Core must hold the edits of another form first.
   */
  beforeSend?: () => Promise<unknown>;
}

export interface UseDocumentFormReturn<Schema extends z.ZodType> {
  form: Form.UseReturn<Schema>;
  /**
   * Sends every edit the form holds.
   * @returns false when a field holds a value that fails its schema, or a send failed.
   */
  flush: () => Promise<boolean>;
  /**
   * Resolves once the Core echoed each edit that the form sent, and the cache applied
   * each change that came with those echoes, to any document. It does not wait for an
   * edit that another form holds. It resolves without an echo, so the cache can miss
   * those changes, when the change stream goes down or misses changes, when the epoch
   * changes, or when the echo is 10 seconds late.
   */
  settled: () => Promise<void>;
  /**
   * @returns the values without each edit the form holds because a value fails its
   * schema, so a copy of them saves.
   */
  savable: () => z.infer<Schema>;
}

export interface UseDocumentForm<Query, Schema extends z.ZodType> {
  (params: UseDocumentFormParams<Query>): UseDocumentFormReturn<Schema>;
}

const WHOLE_DOCUMENT = (): string[] => [];

/** @returns docs, whose transactions run preprocess on the actions of each add. */
const preprocessed = <Key extends record.Key, Doc extends Document, Action>(
  docs: DocumentDomain<Key, Doc, Action>,
  preprocess?: actions.Preprocess<Doc, patch.Action | Action>,
): DocumentDomain<Key, Doc> => ({
  watch: (key) => docs.watch(key),
  beginTransaction: (key) => {
    const tx = docs.beginTransaction(key);
    if (preprocess == null) return tx;
    return {
      ...tx,
      add: (added) => {
        const cached = docs.watch(key).getCached();
        const list = array.toArray(added);
        tx.add(query.isLive(cached) ? preprocess(cached, list) : list);
      },
    };
  },
});

/**
 * @returns the cached name of the document, which can hold a rename not yet saved, or
 * "" once the document left the cache.
 */
const cachedName = <Key extends record.Key, Doc extends Document>(
  docs: DocumentDomain<Key, Doc>,
  key: Key,
): string => {
  const cached = docs.watch(key).getCached();
  return query.isLive(cached) ? cached.name : "";
};

const UNDONE = "The change was undone.";

/** Says why a send failed and what to do now. The raw error goes after it. */
const describeFailure = (error: unknown): string => {
  if (!PathError.matchExact(error)) return UNDONE;
  const plain = strings.startSentence(error.error.message.replace(/\.$/, ""));
  return `${plain}. Fix it, then make the change again. ${UNDONE}`;
};

/**
 * Builds a hook for a form over a document in the client cache, which other clients
 * edit at the same time. The form shows the cached document, re-rendering only the
 * fields a remote edit reaches, and each edit reaches the Core as a path action. Call
 * it once per document type, at module scope.
 */
export const createDocumentForm = <
  Key extends record.Key,
  Doc extends Document,
  Schema extends z.ZodType,
  Query extends DocumentQuery<Key> = DocumentQuery<Key>,
  Action = patch.Action,
>({
  name,
  schema,
  linked = [],
  domain,
  useEnsure,
  toValues,
  pathOf = WHOLE_DOCUMENT,
  preprocess,
}: CreateDocumentFormParams<Key, Doc, Schema, Query, Action>): UseDocumentForm<
  Query,
  Schema
> => {
  const useDocumentForm = ({
    query,
    mode,
    onHasTouched,
    beforeSend,
  }: UseDocumentFormParams<Query>): UseDocumentFormReturn<Schema> => {
    useEnsure({ key: query.key });
    const client = Synnax.use();
    const handleError = Status.useErrorHandler();
    const beforeSendRef = useSyncedRef(beforeSend);
    const create = (): DocumentStore<Key, Doc, Query, z.infer<Schema>> => {
      if (client == null)
        throw new DisconnectedError(`Cannot edit ${name}: no Core connected`);
      const docs = preprocessed(domain(client), preprocess);
      return new DocumentStore({
        client,
        query,
        domain: docs,
        schema,
        linked,
        toValues,
        path: pathOf(query),
        onError: (error) =>
          handleError(error, {
            message: "Failed to save change",
            name: cachedName(docs, query.key),
            description: describeFailure(error),
          }),
        beforeSend: beforeSendRef,
      });
    };
    const [store, setStore] = useState(create);
    if (store.client !== client || !deep.equal(store.query, query)) setStore(create());
    useEffect(() => () => store.close(), [store]);
    const form = Form.use<Schema>({ store, schema, mode, onHasTouched });
    const flush = async (): Promise<boolean> => await store.flush();
    const settled = async (): Promise<void> => await store.settled();
    const savable = (): z.infer<Schema> => store.savable();
    return { form, flush, settled, savable };
  };
  return useDocumentForm;
};
