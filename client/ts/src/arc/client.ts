// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Stream, StreamClient, UnaryClient } from "@synnaxlabs/freighter";
import { array, crdt, deep, type destructor, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import {
  compact,
  createOf,
  encode,
  isUndoable,
  kindOf,
  reduceAll,
} from "@/arc/actions";
import {
  type Action,
  deleteChar,
  dispatchReqZ,
  dispatchResZ,
  insertChar,
  scopedActionZ,
  set,
} from "@/arc/actions.gen";
import { folder } from "@/arc/folder";
import { task as arcTask } from "@/arc/task";
import {
  type Arc,
  arcZ,
  type Change,
  type Key,
  keyZ,
  type New,
  resourceID,
  type RetrieveRequest,
  retrieveRequestZ,
  retrieveResponseZ,
} from "@/arc/types.gen";
import { LINES } from "@/arc/where";
import {
  compareCursors,
  cursor,
  LIST_FIELDS,
  matches,
  retrieveInputZ,
  serverComputed,
  shortcutZ,
} from "@/arc/where.gen";
import type { batch } from "@/batch";
import { channel } from "@/channel";
import { ValidationError } from "@/errors";
import { query } from "@/query";
import { rack } from "@/rack";
import { resource } from "@/resource";
import type { status } from "@/status";
import { task } from "@/task";
import { util } from "@/util";

export const SET_CHANNEL_NAME = "sy_arc_set";
export const DELETE_CHANNEL_NAME = "sy_arc_delete";
// The Core seeds a document from stored text with this replica, so no editor writes
// with it.
const SEED_REPLICA = 1;
const MAX_REPLICA = 0xffffffff;

// The table caches Arcs without their compiled program, module status, or changes. A
// module's status is read through Client.status, and changes through retrieveChanges.
const cachedRequestZ = retrieveRequestZ.omit({
  includeProgram: true,
  includeStatus: true,
  includeChanges: true,
});
export type RetrieveMultipleParams = z.infer<typeof cachedRequestZ>;
const retrieveMultiParamsZ = util.requestInputZ(cachedRequestZ, retrieveInputZ);
const createReqZ = z.object({ dispatchKey: z.string(), arcs: arcZ.array() });
const deleteReqZ = z.object({ keys: keyZ.array() });

const createResZ = z.object({ arcs: arcZ.array() });
const emptyResZ = z.object({});

export const lspMessageZ = z.object({ content: z.string() });
export type LSPMessage = z.infer<typeof lspMessageZ>;

const keyRetrieveRequestZ = z
  .object({ key: keyZ })
  .transform(({ key }): RetrieveRequest => ({ where: { key: { eq: key } } }));

const nameRetrieveRequestZ = z
  .object({ name: z.string() })
  .transform(({ name }): RetrieveRequest => ({ where: { name: { eq: name } } }));

export const singleRetrieveParamsZ = z.union([
  keyRetrieveRequestZ,
  nameRetrieveRequestZ,
]);

export type SingleRetrieveParams = z.input<typeof singleRetrieveParamsZ>;

const retrieveParamsZ = z.union([singleRetrieveParamsZ, retrieveRequestZ]);

export type RetrieveParams = SingleRetrieveParams | RetrieveMultipleParams;

const singleQueryZ = z.union([
  z.strictObject({ key: keyZ }),
  z.strictObject({ name: z.string() }),
  keyZ.transform((key) => ({ key })),
]);

const updateTaskReqZ = z.object({
  key: keyZ,
  rack: rack.keyZ.min(1).optional(),
  unbind: z.boolean().optional(),
  performance: arcTask.performanceZ.optional(),
  autoStart: z.boolean().optional(),
  useUnits: z.boolean().optional(),
});
const updateTaskResZ = z.object({ task: task.payloadZ().nullish() });

const affectedProgramsReqZ = z.union([
  z.strictObject({ arc: keyZ }),
  z.strictObject({ channel: channel.keyZ, actions: channel.actionZ.array() }),
  z.strictObject({ tasks: task.keyZ.array(), correctUnits: z.boolean().optional() }),
]);

/**
 * The change to check: an Arc that starts to read its channels in their units, edits
 * of a channel, or a deploy of tasks. The option correctUnits is as in the options of
 * a provision of a task.
 */
export type AffectedProgramsParams =
  | { arc: Key }
  | { channel: channel.Key; actions: channel.Action[] }
  | { tasks: task.Key[]; correctUnits?: boolean };

const unitMoveZ = z.object({
  channel: channel.keyZ,
  name: z.string(),
  old: z.string(),
  new: z.string(),
});
/**
 * A channel whose new samples get the unit new, while its stored samples stay in the
 * unit old.
 */
export interface UnitMove extends z.infer<typeof unitMoveZ> {}

const takeZ = z.object({
  task: task.keyZ,
  from: task.keyZ,
  name: z.string(),
  channels: z.string().array(),
  running: z.boolean(),
  emptied: z.boolean(),
  refusal: z.string(),
});
/**
 * The channels that a task writes and that another task, from, writes too. A provision
 * with the option takeFrom takes them out of it.
 */
export interface Take extends z.infer<typeof takeZ> {
  /** The name of the task from. */
  name: string;
  /** The names of the channels. */
  channels: string[];
  /** Whether from runs, so that the provision restarts or stops it. */
  running: boolean;
  /** Whether from keeps no channels, so that it cannot run. */
  emptied: boolean;
  /** Why the Core refuses to take the channels, or empty when it does not. */
  refusal: string;
}

const affectedProgramsZ = z.object({
  programs: channel.affectedProgramZ.array(),
  hidden: z.number(),
  unitMoves: unitMoveZ.array(),
  takes: takeZ.array(),
});

/**
 * @returns whether the Arc ignores the unit of a channel, because the channel got it
 * after the Arc first used the channel, and the unit would change what the Arc does.
 */
export const ignoresUnits = ({ units }: Pick<Arc, "units">): boolean =>
  units.some(({ unit }) => unit === channel.IGNORED_UNIT);

/** The records whose programs a change affects. */
export interface AffectedPrograms {
  /** The records that the user can retrieve. */
  programs: channel.AffectedProgram[];
  /** The number of records that the user cannot retrieve. */
  hidden: number;
  /** The channels that get another unit, without those the user cannot retrieve. */
  unitMoves: UnitMove[];
  /**
   * What a deploy can take from the other tasks that write the same channels, without
   * the tasks that the user cannot retrieve.
   */
  takes: Take[];
}

/** The fields of an Arc's task to change. A field left out stays as it is. */
export interface UpdateTaskParams {
  /** Binds the Arc to the rack, creating its task or moving the existing one. */
  rack?: rack.Key;
  /**
   * Removes the Arc from its rack, deleting its task. Leave the other fields out
   * when you set it.
   */
  unbind?: boolean;
  /** Sets how closely the task's runtime holds timer deadlines. */
  performance?: arcTask.Performance;
  /** Sets whether the task starts when its Driver starts. */
  autoStart?: boolean;
  /**
   * Makes the Arc read each channel in the unit of the channel, also one that got its
   * unit after the Arc first used it.
   */
  useUnits?: boolean;
}

export interface ClientConfig {
  unary: UnaryClient;
  stream: StreamClient;
  tasks: task.Client;
  cache: query.Cache;
  statuses: status.Client;
  batch: batch.Client;
}

export class Client extends query.Retriever<
  typeof retrieveMultiParamsZ,
  Key,
  Arc,
  Arc,
  SingleRetrieveParams,
  SingleRetrieveParams
> {
  /** folders creates, renames, deletes, and moves the folders of Arcs. */
  readonly folders: folder.Client;
  private readonly cfg: ClientConfig;
  private readonly dispatcher: actions.Controller<Key, Arc, Action>;
  private readonly store: query.Table<Key, Arc>;
  private readonly taskAnswers: query.Retrieves<Key, task.Task | null>;
  private readonly statusAnswers: query.Retrieves<Key, status.Status | null>;

  constructor(cfg: ClientConfig) {
    const { cache } = cfg;
    // Fetched copies never clobber a doc holding locally replayed edits: the table
    // hydrates if-absent, and hydrate() decides when a fresh network doc replaces the
    // cached one.
    const store = cache.createTable<Key, Arc>({
      name: "Arcs",
      hydrate: "if-absent",
      fetch: async (keys) => await this.execRetrieve(query.keysRequest(keys)),
      listen: [query.createDeleteListener(DELETE_CHANNEL_NAME, keyZ)],
    });
    const dispatcher = new actions.Controller<Key, Arc, Action>({
      store,
      listed: (action) =>
        action.type === "set_folder" || actions.changesField(action, LIST_FIELDS),
      ...actions.cacheHooks(cache),
      reduce: reduceAll,
      send: actions.sender(cfg.unary, "/arc/dispatch", dispatchReqZ, dispatchResZ),
      encode: actions.createEncodeAll(reduceAll, encode),
      isUndoable,
      kindOf,
      compact,
      createOf,
    });
    cache.listen(dispatcher.listener(SET_CHANNEL_NAME, scopedActionZ));
    const single = cache.queries<SingleRetrieveParams, Arc, Key, Arc>({
      name: "Arc",
      table: store,
      fetch: async (q) => [(await this.fetchSingle(q)).key],
      compose: (records) => records[0],
      keyOf: (q) => ("key" in q ? q.key : null),
      matches: (a, q) => ("key" in q ? a.key === q.key : a.name === q.name),
      single: true,
    });
    super(cache, {
      name: "Arc",
      table: store,
      shortcut: shortcutZ,
      request: {
        list: { cursor, compare: compareCursors },
        schema: retrieveMultiParamsZ,
        fetch: async (req) =>
          await this.store.track(async (since) => {
            const { records, seq } = await this.execRetrieve(req);
            return { records: records.map((a) => this.hydrate(a, since, seq)), seq };
          }),
        matches: (a, req) => matches(LINES, a, req.where),
        serverComputed: (req) => serverComputed(LINES, req.where),
      },
      single: { schema: singleQueryZ, space: single },
    });
    this.cfg = cfg;
    this.folders = new folder.Client({
      unary: cfg.unary,
      cache,
      arcs: store,
      batch: cfg.batch,
    });
    this.store = store;
    this.dispatcher = dispatcher;
    const composedTasks = cache.derive<task.Key, Omit<task.Task, "status">, task.Task>({
      name: "Arc tasks",
      source: this.cfg.tasks.store,
      compose: (record) => this.composeTask(record),
      equal: (a, b) => deep.equal(a.payload, b.payload),
      triggers: [
        query.deriveTrigger(this.cfg.statuses.store, (event) =>
          this.cfg.statuses.ownerKeys(event, "task"),
        ),
      ],
    });
    this.taskAnswers = cache.queries<Key, task.Task | null, task.Key, task.Task>({
      name: "Arc task",
      table: composedTasks,
      fetch: async (q) => {
        const tsk = await this.fetchTask(q);
        return tsk == null ? [] : [tsk.key];
      },
      compose: (records) => records[0] ?? null,
      matches: (t, q) => arcTask.arcKeyOf(t) === q,
    });
    this.statusAnswers = cache.queries<
      Key,
      status.Status | null,
      status.Key,
      status.Status
    >({
      name: "Arc status",
      table: this.cfg.statuses.store,
      fetch: async (q) =>
        (await this.cfg.statuses.retrieveOwned([resourceID(q)])).map(({ key }) => key),
      compose: (records) => records[0] ?? null,
      matches: (s, q) => s.owner != null && resource.idsEqual(s.owner, resourceID(q)),
    });
  }

  async create(arc: New, opts?: query.WriteOptions<Arc[]>): Promise<Arc>;
  async create(arcs: New[], opts?: query.WriteOptions<Arc[]>): Promise<Arc[]>;
  async create(
    arcs: New | New[],
    opts: query.WriteOptions<Arc[]> = {},
  ): Promise<Arc | Arc[]> {
    const isMany = Array.isArray(arcs);
    // The Core sets reads and writes at each compile and refuses them at a create. A
    // restore creates an Arc from its retrieved record, which holds them.
    const optimistic = array
      .toArray(arcs)
      .map((a) => ({ ...zod.parse(arcZ, a, { label: "Arc" }), reads: [], writes: [] }));
    const res = await query.optimistic({
      rollbacks: [this.store.set(optimistic)],
      onOptimistic: () => opts.onOptimistic?.(optimistic),
      commit: async () =>
        await this.dispatcher.create(
          optimistic.map(({ key }) => key),
          async (dispatchKey) =>
            await this.cfg.unary.send(
              "/arc/create",
              { dispatchKey, arcs: optimistic },
              createReqZ,
              createResZ,
            ),
        ),
    });
    this.store.set(res.arcs);
    return isMany ? res.arcs : res.arcs[0];
  }

  /**
   * Changes the Arc's task. Returns the task, or null after an unbind.
   * @throws {ValidationError} when unbinding while the task is running, when
   * unbinding and setting another field, when setting a task setting of an Arc with
   * no rack, or when the Arc does not compile with the units that it must use.
   */
  async updateTask(key: Key, params: UpdateTaskParams): Promise<task.Task | null> {
    // Drops an unbound task from the cache so it is not served until the delete
    // signal lands.
    const unbound = params.unbind === true ? await this.retrieveTask(key) : null;
    const res = await query.optimistic({
      rollbacks: this.setCachedSettings(key, params),
      commit: async () =>
        await this.cfg.unary.send(
          "/arc/update-task",
          { key, ...params },
          updateTaskReqZ,
          updateTaskResZ,
        ),
    });
    if (res.task == null) {
      if (unbound != null) this.cfg.tasks.dropCached(unbound.key);
      return null;
    }
    const tsk = this.cfg.tasks.sugar(res.task);
    this.cfg.tasks.store.set(tsk);
    return tsk;
  }

  // Shows new task settings in the cache before the Core answers. A rack change waits
  // for the Core, which gives the task a new key. The rollback puts back only the
  // settings that still show this update's values, so it keeps any later write.
  private setCachedSettings(
    key: Key,
    { rack, autoStart, performance }: UpdateTaskParams,
  ): destructor.Destructor[] {
    if (rack != null || (autoStart == null && performance == null)) return [];
    const { store } = this.cfg.tasks;
    const [cached] = store.get((t) => arcTask.arcKeyOf(t) === key);
    if (cached == null) return [];
    const withConfig = (t: task.Task, config: task.Task["config"]): task.Task =>
      this.cfg.tasks.sugar({ ...t.payload, config });
    const config = { ...cached.config };
    if (autoStart != null) config.autoStart = autoStart;
    if (performance != null) config.performance = performance;
    store.set(withConfig(cached, config));
    const rollback = () => {
      store.set(cached.key, (current) => {
        if (current == null) return undefined;
        const restored = { ...current.config };
        if (autoStart != null && restored.autoStart === autoStart)
          restored.autoStart = cached.config.autoStart;
        if (performance != null && restored.performance === performance)
          restored.performance = cached.config.performance;
        return withConfig(current, restored);
      });
    };
    return [rollback];
  }

  /**
   * Changes the name of the Arc with key. Its handle, which imports and links name it
   * by, stays.
   * @throws {ValidationError} if another entry of its folder has the name.
   */
  async rename(key: Key, name: string): Promise<void> {
    await this.dispatcher.send(key, [set({ path: ["name"], value: name })]);
  }

  /**
   * Replaces the text of the text-mode Arc with the key. Edits that other editors make
   * between the read and the write merge into the result.
   * @throws {NotFoundError} if no Arc has the key.
   * @throws {ValidationError} if the Arc is a graph-mode Arc.
   */
  async setText(key: Key, text: string): Promise<void> {
    const { source } = await this.retrieve(key);
    if (source.mode !== "text")
      throw new ValidationError(`Arc ${key} is a graph-mode Arc and has no text`);
    const { doc } = source.text;
    const used = new Set(doc.inserts.map(({ id }) => id.replica));
    let replica: number;
    do
      replica =
        SEED_REPLICA + 1 + Math.floor(Math.random() * (MAX_REPLICA - SEED_REPLICA));
    while (used.has(replica));
    const edit = new crdt.Text(replica);
    edit.load(doc);
    const deletes = edit.delete(0, edit.len());
    const inserts = edit.insert(0, text);
    await this.dispatcher.send(key, [
      ...deletes.map((op) => deleteChar(op)),
      ...inserts.map((op) => insertChar(op)),
    ]);
  }

  private async retrieveTask(key: Key): Promise<task.Task | null> {
    return await this.taskAnswers.retrieve(key);
  }

  /**
   * Cached queries for the task deployed for an Arc, keyed by the Arc's key. Resolves
   * null when the Arc has no task.
   */
  get task(): query.Retrieves<Key, task.Task | null> {
    return this.taskAnswers;
  }

  /**
   * Cached queries for the compile status of a module, keyed by the module's key.
   * Resolves null for an automation and for a module the Core has not compiled.
   */
  get status(): query.Retrieves<Key, status.Status | null> {
    return this.statusAnswers;
  }

  async delete(keys: Key | Key[], opts: query.WriteOptions = {}): Promise<void> {
    const keysArr = array.toArray(keys);
    const drop = () => this.store.delete(keysArr);
    await query.optimistic({
      rollbacks: [drop()],
      onOptimistic: opts.onOptimistic,
      commit: async () =>
        await this.cfg.unary.send(
          "/arc/delete",
          { keys: keysArr },
          deleteReqZ,
          emptyResZ,
        ),
    });
    drop();
  }

  /** Subscribes to every Arc delete delivered to the cache. */
  onDelete(handler: (key: Key) => void): destructor.Destructor {
    return util.onDelete(this.store, handler);
  }

  async openLSP(): Promise<Stream<typeof lspMessageZ, typeof lspMessageZ>> {
    return await this.cfg.stream.stream("/arc/lsp", lspMessageZ, lspMessageZ);
  }

  /**
   * Applies actions to the cached Arc and sends them to the server, recording an
   * undoable entry unless `opts.unrecorded` is true. Rolls back the local apply and
   * rethrows on send failure.
   * @throws {NotCachedError} if the Arc isn't cached, before any change.
   */
  async dispatch(
    key: Key,
    actions: Action | Action[],
    opts: actions.Options<Arc, Action> = {},
  ): Promise<boolean> {
    return await this.dispatcher.dispatch(key, array.toArray(actions), opts);
  }

  /**
   * Reverts the Arc's most recent undoable entry. Returns false when nothing is
   * undoable.
   */
  async undo(key: Key): Promise<boolean> {
    return await this.dispatcher.undo(key);
  }

  /**
   * Re-applies the Arc's most recently undone entry. Returns false when nothing is
   * redoable.
   */
  async redo(key: Key): Promise<boolean> {
    return await this.dispatcher.redo(key);
  }

  /** Whether the Arc has a live undo entry. */
  hasUndo(key: Key): boolean {
    return this.dispatcher.hasUndo(key);
  }

  /** Whether the Arc has a live redo entry. */
  hasRedo(key: Key): boolean {
    return this.dispatcher.hasRedo(key);
  }

  /**
   * Subscribes to changes in the Arc's undo/redo stacks. Returns a destructor that
   * unsubscribes.
   */
  onUndoStateChange(callback: () => void, key?: Key): destructor.Destructor {
    return this.dispatcher.onUndoStateChange(callback, key);
  }

  /**
   * Stages actions committed atomically as one undoable entry.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction(key: Key, kind?: string): actions.Transaction<Action> {
    return this.dispatcher.transaction(key, kind);
  }

  /**
   * The differences between the automation's content and the content its task last
   * ran, as the Core last saw it. Empty for a module and for an automation that was
   * never deployed.
   */
  async retrieveChanges(key: Key): Promise<Change[]> {
    const where = { key: { eq: key } };
    const { records: arcs } = await this.execRetrieve({ where, includeChanges: true });
    util.checkForMultipleOrNoResults("Arc", { where }, arcs, true);
    const a = arcs[0];
    return a.type === "automation" ? a.changes : [];
  }

  /**
   * The records whose programs take other numbers, lose samples, or do not compile
   * after a change, and for a deploy of tasks, the channels that it can take from other
   * tasks. Changes nothing. A task that a deploy would refuse adds no record.
   */
  async retrieveAffectedPrograms(
    params: AffectedProgramsParams,
  ): Promise<AffectedPrograms> {
    return await this.cfg.unary.send(
      "/arc/affected-programs",
      params,
      affectedProgramsReqZ,
      affectedProgramsZ,
    );
  }

  private async execRetrieve(
    params: SingleRetrieveParams | RetrieveRequest,
  ): Promise<query.Answer<Arc>> {
    const res = await this.cfg.unary.send(
      "/arc/retrieve",
      params,
      retrieveParamsZ,
      retrieveResponseZ,
    );
    return { records: res.arcs, seq: res.seq };
  }

  // Dispatch mutates documents server-side (including materialized text), so a cached
  // copy is only as fresh as the streamer. Fetches always hit the network; only the
  // server materializes text.
  private async fetchSingle(q: SingleRetrieveParams): Promise<Arc> {
    const { where } = singleRetrieveParamsZ.parse(q);
    return await this.store.track(async (since) => {
      const { records: arcs, seq } = await this.execRetrieve({ where });
      util.checkForMultipleOrNoResults("Arc", { where }, arcs, true);
      return this.hydrate(arcs[0], since, seq);
    });
  }

  // Answers reuse the identical store doc so selector references stay stable; a fresher
  // network doc replaces it and answers. While a locally replayed dispatch awaits its
  // echo the replayed doc stays, but the network doc answers: it carries the
  // server-materialized text.
  private hydrate(a: Arc, since: query.Stamp, seq?: number): Arc {
    if (this.dispatcher.hasPending(a.key)) {
      this.store.ingest(a, { since, seq });
      return a;
    }
    const prev = this.store.get(a.key);
    this.store.ingest(a, { mode: "set", since, seq });
    return prev != null && deep.equal(prev, a) ? prev : a;
  }

  // The status is parsed because the status table holds every domain's statuses
  // generically.
  private composeTask(cached: Omit<task.Task, "status">): task.Task {
    const cachedStatus = this.cfg.statuses.ownedBy(task.resourceID(cached.key));
    const payload = cached.payload;
    if (cachedStatus == null) return this.cfg.tasks.sugar(payload);
    const parsed = task.defaultStatusZ.safeParse(cachedStatus);
    if (!parsed.success) return this.cfg.tasks.sugar(payload);
    return this.cfg.tasks.sugar({ ...payload, status: parsed.data });
  }

  private async fetchTask(arcKey: Key): Promise<task.Task | null> {
    const [tsk] = await this.cfg.tasks.retrieve({ arcs: [arcKey] });
    return tsk ?? null;
  }
}
