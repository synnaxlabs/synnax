// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { UnaryClient } from "@synnaxlabs/freighter";
import {
  array,
  caseconv,
  deep,
  destructor,
  errors,
  id,
  map,
  narrow,
  observe,
  type record,
  scheduler,
  TimeSpan,
  TimeStamp,
  zod,
} from "@synnaxlabs/x";
import type { z } from "zod";

import { type DispatchPayload, isPathAction } from "@/actions/actions";
import type { batch } from "@/batch";
import {
  asTooLarge,
  AuthError,
  InternalError,
  isConnectionError,
  isRefusal,
  NotCachedError,
  NotFoundError,
  ReversalTooLargeError,
  sizeChecked,
  TooLargeError,
} from "@/errors";
import { query } from "@/query";

const DEFAULT_COALESCE_WINDOW = TimeSpan.milliseconds(500);
const DEFAULT_STACK_CAP = 200;
const STALE_AUTO_ADVANCE_CAP = 10;
const ECHO_DEADLINE = TimeSpan.seconds(10);
// A frame with more actions than this applies in slices, which start at this size.
const SLICE_ACTIONS = 16;
const SLICE_MS = 10;

export interface StackEntry<Action> {
  /** Stays the same when the entry coalesces or is made again after a failed send. */
  key: string;
  forward: Action[];
  inverse: Action[];
  kind: string;
  /** Wall-clock push time, used only for coalescing. */
  ts: TimeStamp;
  /** Tick of the earliest push, used to order the entry against transactions. */
  tick: number;
  targets: readonly string[];
}

interface Entry<Action> extends StackEntry<Action> {
  /** Tick at which the inverse was made. A later remote touch makes the entry stale. */
  madeAt: number;
}

interface UndoState<Action> {
  undo: Entry<Action>[];
  redo: Entry<Action>[];
  /** The ticks of the remote touches of each target, in order. */
  remoteTouched: Record<string, number[]>;
}

// isStale reports whether another writer touched a target after the entry was made.
const isStale = <A>(state: UndoState<A>, { targets, madeAt }: Entry<A>): boolean =>
  targets.some((t) => (state.remoteTouched[t]?.at(-1) ?? 0) > madeAt);

const ZERO_UNDO = <A>(): UndoState<A> => ({ undo: [], redo: [], remoteTouched: {} });

const join = <A>(top: Entry<A>, next: Entry<A>): Entry<A> => ({
  key: top.key,
  forward: [...top.forward, ...next.forward],
  inverse: [...next.inverse, ...top.inverse],
  kind: next.kind,
  ts: next.ts,
  tick: top.tick,
  madeAt: top.madeAt,
  targets: [...new Set([...top.targets, ...next.targets])],
});

const capped = <A>(stack: Entry<A>[], cap: number): Entry<A>[] =>
  stack.length > cap ? stack.slice(stack.length - cap) : stack;

// A remade entry merges only into the entry it merged into the first time.
const pushOnto = <A>(
  stack: Entry<A>[],
  next: Entry<A>,
  window: TimeSpan,
  cap: number,
  remade: boolean,
): Entry<A>[] => {
  const top = stack.at(-1);
  const mergeable =
    top != null &&
    (remade
      ? top.key === next.key
      : top.kind === next.kind &&
        next.ts.span(top.ts).lessThanOrEqual(window) &&
        array.equalUnordered(top.targets, next.targets));
  return capped(
    mergeable ? [...stack.slice(0, -1), join(top, next)] : [...stack, next],
    cap,
  );
};

/** The first push of an entry, which a failed send makes again. */
type Pushed = Pick<Entry<unknown>, "key" | "ts" | "tick">;

/** Opened is the undo stack as a transaction that gathers found it when it began. */
interface Opened<A> {
  /** tick is the last tick before the transaction began. */
  tick: number;
  /** below is the top entry of the stack when the transaction began. */
  below?: Entry<A>;
  /** A queued undo still names this group if its last edit fails. */
  groupKey?: string;
}

// Joins every entry pushed since the transaction opened, and next when there is one,
// under the key of the last. An edit since then that merged into the entry below comes
// back out of it with a new key and the first tick after the open, so a transaction
// that opened at the same tick or before also gathers it.
const gatherOnto = <A>(
  stack: Entry<A>[],
  next: Entry<A> | null,
  { tick, below, groupKey }: Opened<A>,
  cap: number,
): Entry<A>[] => {
  let start = stack.length;
  while (start > 0 && stack[start - 1].tick > tick) start--;
  const rest = stack.slice(0, start);
  const since = stack.slice(start);
  const under = rest.at(-1);
  if (
    below != null &&
    under?.key === below.key &&
    under.forward.length > below.forward.length
  ) {
    rest[rest.length - 1] = below;
    since.unshift({
      ...under,
      key: id.create(),
      forward: under.forward.slice(below.forward.length),
      inverse: under.inverse.slice(0, under.inverse.length - below.inverse.length),
      tick: tick + 1,
    });
  }
  const gathered = next == null ? since : [...since, next];
  const last = gathered.at(-1);
  if (last == null) return stack;
  return capped(
    [...rest, { ...gathered.reduce(join), key: groupKey ?? last.key }],
    cap,
  );
};

export interface Reducer<State extends query.Data, Action> {
  (
    state: State,
    actions: Action[],
  ): {
    next: State;
    inverse: Action[];
    targets: readonly string[];
    touches?: readonly string[];
  };
}

// Lists every target that an edit makes stale in the entries of other edits.
const touchedBy = ({
  targets,
  touches = [],
}: {
  targets: readonly string[];
  touches?: readonly string[];
}): readonly string[] => [...targets, ...touches];

/** Result of preparing to undo or redo. The caller applies `actions` and runs
 *  `commit` on success (which itself returns a destructor for failure-rollback). */
export interface Reversal<Action> {
  actions: Action[];
  commit: () => destructor.Destructor;
}

export interface CommitOptions {
  /**
   * Joins the commit's undo entry to every entry made while the transaction was open,
   * so one undo takes back the transaction and the edits made during it. An entry from
   * before the transaction stays apart, even when one of those edits merged into it. A
   * transaction with no actions of its own sends nothing, and still joins the entries
   * made while it was open. The commit first waits until each transaction on the doc
   * that opened after this one, and is open at the commit, commits or aborts.
   */
  gathers?: boolean;
}

/**
 * A staged set of dispatches committed atomically as one undoable. Commit
 * resolves false when there is nothing to send; a send failure rolls back the
 * staged state and rethrows.
 */
export interface Transaction<Action> {
  /** Returns the original error if a rollback invalidated a staged edit. */
  error?: () => Error | undefined;
  /**
   * @throws {Error} if a rollback invalidated a staged edit. Throws the stored error.
   * @throws {NotCachedError} if the doc is no longer cached, after it aborts the
   * transaction.
   */
  add: (actions: Action | Action[]) => void;
  /**
   * @throws {Error} if a rollback invalidated a staged edit. Rejects with the stored
   * error before any send.
   * @throws {NotCachedError} if the doc is no longer cached, before any send.
   * @throws {Error} if the doc without the open transactions cannot hold the actions,
   * before any send.
   */
  commit: (opts?: CommitOptions) => Promise<boolean>;
  abort: () => void;
  /**
   * Resolves once the Core echoed the dispatch that sent the committed actions, and the
   * cache applied each change that came with the echo, to any document. It does not
   * wait for other dispatches or open transactions on the doc. It resolves without the
   * echo, so the cache can miss those changes, when the change stream goes down or
   * misses changes, when the epoch changes, or when the echo is 10 seconds late. It
   * resolves at once when the commit has not resolved, failed, or sent nothing.
   */
  settled: () => Promise<void>;
}

/**
 * Sends a document's processed actions to the Core. Receives the controller-generated
 * dispatch key, held as pending before the call, so the broadcast echo is recognized as
 * own. Resolves to the actions the Core added to the dispatch, which its echo carries
 * after the sent actions. Reports only errors decoded from this dispatch's response
 * to onResponseError. A send without that evidence never retries a batch.
 */
export interface SendDispatch<Key, Action> {
  (
    key: Key,
    actions: Action[],
    dispatchKey: string,
    onResponseError?: (error: Error) => void,
  ): Promise<Action[]>;
  /**
   * Checks an edit before the cached doc takes it.
   * @throws {TooLargeError} if the edit is too large to send.
   */
  check?: (key: Key, actions: Action[]) => void;
}

/** Builds the send for a domain's dispatch endpoint, which posts to the target. */
export const sender = <Key, Action>(
  unary: UnaryClient,
  target: string,
  reqZ: z.ZodType<{ key: Key; dispatchKey: string; actions: Action[] }>,
  resZ: z.ZodType<{ actions: Action[] }>,
): SendDispatch<Key, Action> => {
  const send: SendDispatch<Key, Action> = async (
    key,
    actions,
    dispatchKey,
    onResponseError,
  ) =>
    (
      await sizeChecked(
        async () =>
          await unary.send(
            target,
            { key, dispatchKey, actions },
            reqZ,
            resZ,
            undefined,
            onResponseError,
          ),
        "change",
      )
    ).actions;
  send.check = (key, actions) => {
    try {
      unary.checkSize?.(target, { key, dispatchKey: id.create(), actions }, reqZ);
    } catch (e) {
      throw asTooLarge(e, "change");
    }
  };
  return send;
};

/** Rewrites an action batch against the current document before replay. */
export type Preprocess<State, Action> = (state: State, actions: Action[]) => Action[];

/** Options accepted by domain-client dispatch methods. */
export interface Options<State, Action> {
  /**
   * Per-call action rewrite requiring caller context the domain client lacks
   * (e.g. diagram geometry). Runs against the cached doc before replay.
   */
  preprocess?: Preprocess<State, Action>;
  /**
   * unrecorded makes the dispatch record no undo entry, for a change that is not the
   * user's own edit. Earlier entries that touch what it changes go stale, as they do
   * for a change from another writer.
   */
  unrecorded?: boolean;
}

/** The action-dispatch surface a document domain client exposes. */
export interface Domain<Key extends record.Key, State extends query.Data, Action> {
  /** @throws {NotCachedError} if the document is not cached, before any change. */
  dispatch(
    key: Key,
    actions: Action | Action[],
    opts?: Options<State, Action>,
  ): Promise<boolean>;
  undo(key: Key): Promise<boolean>;
  redo(key: Key): Promise<boolean>;
  hasUndo(key: Key): boolean;
  hasRedo(key: Key): boolean;
  onUndoStateChange(callback: () => void, key?: Key): destructor.Destructor;
  /** @throws {NotCachedError} if the document is not cached. */
  beginTransaction(key: Key, kind?: string): Transaction<Action>;
}

/**
 * The canonical wire shape for a broadcast action frame. The consumer's `schema` must
 * produce this shape (use a zod transform if the server emits differently-named
 * fields). `seq` is the number of the commit that applied the actions: a frame at or
 * below the seq of the read that the cached doc holds is in the doc already. See
 * `applyRemote`. `dispatchKey` is the client-generated batch identifier the originator
 * holds as pending before sending, so it recognizes its own echoes.
 */
export interface Frame<Key, Action> {
  key: Key;
  dispatchKey: string;
  seq: number;
  actions: Action[];
}

type AppliedActions<State extends query.Data, Action> = ReturnType<
  Reducer<State, Action>
>;

/** Parse a sample into a frame at once, or with pauses between its actions. */
interface Parsers<Key, Action> {
  parse: (sample: unknown) => Frame<Key, Action>;
  parseSliced: (
    sample: unknown,
    slicer: scheduler.Slicer,
  ) => Promise<Frame<Key, Action>>;
}

/** The result of actions on a base, made in slices before the frame applies. */
interface Slices<State extends query.Data, Action> {
  base: State;
  actions: Action[];
  /** Applies the actions, or throws what they threw. */
  result: () => AppliedActions<State, Action>;
}

/** A frame without its actions, and the sample that holds them. */
interface SkimmedFrame<Key, Action> extends Frame<Key, Action> {
  sample: unknown;
}

export interface ControllerParams<
  Key extends record.Key,
  State extends query.Data,
  Action,
> {
  /** The table holding the documents this controller dispatches over. */
  store: query.Table<Key, State>;
  /** Reports listener errors that have no caller to throw to. */
  onError: (error: Error) => void;
  /**
   * Subscribes to the connection epoch of the cache that owns the store. A new epoch
   * means echoes may have been lost, and epoch 0 means the cache was reset.
   */
  onEpoch: (callback: (epoch: number) => void) => destructor.Destructor;
  /**
   * Subscribes to the change stream of the cache going down. No echo arrives until the
   * next epoch.
   */
  onStreamDown: (callback: () => void) => destructor.Destructor;
  /**
   * Subscribes to the change stream of the cache missing changes. The stream stays
   * open, but the echoes of the dispatches sent before the miss may never arrive.
   */
  onMissed: (callback: () => void) => destructor.Destructor;
  /**
   * Resolves once the cache that owns the store has applied each change its stream
   * received so far, to every document.
   */
  applied: () => Promise<void>;
  /**
   * Replaces each named reference to a deleted record in the actions of an undo or a
   * redo. The Core refuses a reference to a record that it does not hold. Defaults to
   * no change.
   */
  inlineDeleted?: <T>(actions: T) => T;
  reduce: Reducer<State, Action>;
  /** Sends dispatches to the Core. Supplied by the caller so the controller stays free
   *  of network concerns. Omit it for documents that take no dispatches. */
  send?: SendDispatch<Key, Action>;
  /**
   * Converts the actions that a caller dispatches or adds to a transaction into the
   * form the Core stores, against the cached doc. Undo and redo send actions that are
   * already in that form. Defaults to no change.
   */
  encode?: (state: State, actions: Action[]) => Action[];
  isUndoable?: (action: Action) => boolean;
  kindOf?: (actions: Action[]) => string;
  /**
   * Drops the actions of an undo or a redo that later ones replace. The entry of a drag
   * holds the actions of every frame, too many for one request.
   */
  compact?: (actions: Action[]) => Action[];
  /**
   * Returns the document carried by an action of type "create", undefined otherwise.
   * Lets remote frames for never-cached documents ingest instead of drop.
   */
  createOf?: (action: Action) => State | undefined;
  /**
   * Returns whether an action changes a field that a list reads. A remote frame with
   * such an action fetches a document the store does not hold, since a list may now
   * admit it. It also gets actions in the form that the Core sent, so it can read only
   * the type and the path.
   */
  listed?: (action: Action) => boolean;
  coalesceWindow?: TimeSpan;
  stackCap?: number;
  /** Clock stamping entries for the coalesce window. Defaults to TimeStamp.now. */
  now?: () => TimeStamp;
}

type CacheHooks = Pick<
  ControllerParams<record.Key, query.Data, unknown>,
  "onError" | "onEpoch" | "onStreamDown" | "onMissed" | "applied" | "inlineDeleted"
>;

/** The hooks of a controller whose store the cache owns. */
export const cacheHooks = (cache: query.Cache): CacheHooks => ({
  onError: cache.onError,
  onEpoch: (callback) => cache.onEpoch(callback),
  onStreamDown: (callback) => cache.onStreamDown(callback),
  onMissed: (callback) => cache.onMissed(callback),
  applied: async () => await cache.applied(),
  inlineDeleted: (actions) => cache.inlineDeleted(actions),
});

/** A read that wrote a doc, with the seq of the Core read and the tick of the write. */
interface Read {
  seq: number;
  tick: number;
}

/** A dispatch applied to the cached doc whose echo has not arrived. */
interface Pending<Action> {
  dispatchKey: string;
  actions: Action[];
  /** The epoch in which the send started. */
  epoch: number;
  /** The misses of the change stream before the send started. */
  misses: number;
  /**
   * The actions the Core broadcasts for the dispatch. Undefined until it applies it.
   */
  echo?: Action[];
  /** Fires when the echo is late. */
  deadline?: ReturnType<typeof setTimeout>;
  create?: boolean;
}

/**
 * A transaction that has not committed or aborted. A commit that gathers stays open
 * while it waits.
 */
interface Open<Action> {
  entry: Pending<Action>;
  /** A failed edit removed a prerequisite of the staged actions. */
  error?: Error;
  /** Resolves when the transaction commits or aborts. */
  closed: Promise<void>;
  resolve: () => void;
}

/** The dispatch state of a doc that has pending entries. */
interface Rebase<State, Action> {
  /** The doc as the Core holds it, without the pending entries. */
  base: State;
  pending: Array<Pending<Action>>;
}

interface Applied<Action> {
  processed: Action[];
  inverse: Action[];
  targets: readonly string[];
  touches?: readonly string[];
}

/** A queued edit and the actions it sends. */
interface Queued<State, Action> {
  actions: Action[];
  /**
   * Reverts what the edit changed outside its pending entry, such as its undo entry.
   */
  rollback: destructor.Destructor;
  /** Makes the edit again on the current document. Null when nothing is left to do. */
  remake: () => Made<State, Action> | null;
  /**
   * Runs when the edit is refused as too large on its own, after its rollback. Returns
   * the error for the caller.
   */
  tooLarge?: (refusal: Error) => Error;
}

/** An edit to queue, and the cached doc before and after it. */
interface Made<State, Action> {
  edit: Queued<State, Action>;
  /** Undefined when the doc isn't cached. */
  doc?: { current: State; next: State };
}

/** A queued edit, and the result that its caller awaits. */
interface Member<State, Action> {
  edit: Queued<State, Action>;
  /** Undo stack snapshots and gathers at this point in the queue, in order. */
  after?: Array<() => void>;
  /**
   * Resolves to the dispatch key of the entry that sent the edit, or null when nothing
   * was sent.
   */
  result: PromiseWithResolvers<string | null>;
}

/** Dispatches sent together as one, held as one pending entry. */
interface Batch<State, Action> {
  confirmed?: boolean;
  entry: Pending<Action>;
  members: Array<Member<State, Action>>;
  /** The original refusal for an edit that must send alone. */
  refusal?: Error;
}

interface Queue<State, Action> {
  sending?: Batch<State, Action>;
  /** Refused edits send alone before the batch that accepts new edits. */
  waiting: Array<Batch<State, Action>>;
}

const revert = (batch: Batch<unknown, unknown>): void =>
  batch.members.toReversed().forEach(({ edit }) => edit.rollback());

/** A prepared edit's actions and the undo stack mutation that records them. */
interface Prepared<Action> {
  actions: Action[];
  commit: (applied: Applied<Action>) => destructor.Destructor;
  /**
   * Runs when the actions are refused as too large on their own. Returns the error for
   * the caller.
   */
  tooLarge?: (refusal: Error) => Error;
}

/**
 * Does work on a doc that the store does not hold yet. It pauses the slicer between its
 * steps.
 */
export interface PrepareHandler<State> {
  (next: State, slicer: scheduler.Slicer): Promise<void>;
}

/** The channel listener of a controller. */
export interface Listener<Key extends record.Key, Action> extends query.Listener<
  z.ZodType<Frame<Key, Action>>
> {
  /**
   * Applies frames. A caller must await the promise that a large frame gives before it
   * passes the next frames.
   */
  onChange: (this: void, frames: Frame<Key, Action>[]) => void | Promise<void>;
}

/**
 * Owns the action-dispatch loop for one document table: local apply, per-doc undo/redo
 * stacks, echo recognition, and remote-frame application. The cached doc of a key with
 * pending dispatches is its base, as the Core holds it, with the pending dispatches
 * applied on top. A foreign frame applies to the base, and the pending dispatches apply
 * again on the result, so the doc stays in the order the Core applies them. Another
 * writer to the table writes the base, and its rollback restores the base. A failed
 * send removes its dispatch the same way. All dispatch bookkeeping is
 * session-local and dropped when a document is deleted.
 */
export class Controller<Key extends record.Key, State extends query.Data, Action> {
  private readonly docs: query.Table<Key, State>;
  private readonly undos: query.Table<Key, UndoState<Action>>;
  private readonly edits = new observe.Observer<{ key: Key; actions: Action[] }>();
  /** What the frames that apply next reduce to. */
  private slices: Array<Slices<State, Action>> = [];
  private readonly preparers = new Map<Key, Set<PrepareHandler<State>>>();
  private readonly params: Required<
    Omit<
      ControllerParams<Key, State, Action>,
      "store" | "onEpoch" | "onStreamDown" | "onMissed" | "send"
    >
  > &
    Pick<ControllerParams<Key, State, Action>, "send">;
  /** By doc, the reads that wrote it, oldest first, each at a higher seq. */
  private readonly reads = new Map<Key, Read[]>();
  /**
   * By doc, the dispatch keys of entries settled without their echo, each with the
   * epoch in which it settled.
   */
  private readonly unechoed = new Map<Key, Map<string, number>>();
  /** Docs to fetch again once they hold no pending entry. */
  private readonly stale = new Set<Key>();
  private readonly rebases = new Map<Key, Rebase<State, Action>>();
  /** Callers of settled, waiting for a doc to hold no pending entry. */
  private readonly settling = new Map<Key, Array<() => void>>();
  /**
   * By dispatch key, the callers of a transaction's settled, waiting for the sent entry
   * to leave the pending entries. A sent entry never merges into another.
   */
  private readonly echoing = new Map<string, Array<() => void>>();
  /**
   * By doc, the transactions that have not committed or aborted, in the order they
   * opened. An open transaction sends after the other pending entries.
   */
  private readonly transactions = new Map<Key, Array<Open<Action>>>();
  private epoch = 0;
  /** Counts the misses of the change stream. */
  private misses = 0;
  /** Whether the change stream is live, so echoes can arrive. */
  private live = false;
  /** Whether this controller is writing the table, so its interceptor stays out. */
  private writing = false;
  // Monotonic counter ordering entry pushes against remote touches. Program
  // order is the ground truth here; the wall clock ties within a millisecond
  // and steps on sleep/wake or NTP resync, so it cannot be trusted for this.
  private tick = 0;
  // The Core applies dispatches in arrival order, so each document has at most one send
  // in flight. A key is present while its send or create is in flight, and holds the
  // batches queued behind it.
  private readonly queues = new Map<Key, Queue<State, Action>>();
  // Documents with a fetch in flight, each with whether a frame or a write for it came
  // during the fetch.
  private readonly fetching = new Map<Key, boolean>();
  // The table stamp at which the last fetch of each doc began.
  private readonly fetchedAt = new Map<Key, query.Stamp>();

  constructor(opts: ControllerParams<Key, State, Action>) {
    this.params = {
      onError: opts.onError,
      applied: opts.applied,
      inlineDeleted: opts.inlineDeleted ?? ((actions) => actions),
      reduce: opts.reduce,
      send: opts.send,
      encode: opts.encode ?? ((_, actions) => actions),
      isUndoable: opts.isUndoable ?? (() => true),
      kindOf: opts.kindOf ?? (() => "default"),
      compact: opts.compact ?? ((actions) => actions),
      createOf: opts.createOf ?? (() => undefined),
      listed: opts.listed ?? (() => false),
      coalesceWindow: opts.coalesceWindow ?? DEFAULT_COALESCE_WINDOW,
      stackCap: opts.stackCap ?? DEFAULT_STACK_CAP,
      now: opts.now ?? (() => TimeStamp.now()),
    };
    this.docs = opts.store;
    // Undo states are rebuilt objects on every update; comparing them would
    // be pure waste, so equality is disabled.
    this.undos = new query.Table<Key, UndoState<Action>>({
      name: this.docs.name,
      onError: this.params.onError,
      equal: () => false,
    });
    // Stacks are session-local: when a document is deleted (tombstoned), its
    // dispatch bookkeeping goes with it.
    this.docs.subscribe((event) => {
      if (event.variant === "delete") this.drop(event.key);
      else if (event.origin === "fetch") this.addRead(event.key);
    });
    // A doc with local edits or undo history must stay cached. A trim drops the others
    // with no delete event.
    this.docs.hold({
      held: () => [...this.rebases.keys(), ...this.queues.keys(), ...this.undos.keys()],
      drop: (keys) =>
        keys.forEach((key) => {
          this.reads.delete(key);
          this.fetchedAt.delete(key);
        }),
      creating: () => this.creating(),
      // A fetch that began at or after the write, in flight or done, repairs the doc.
      skipped: (writes) =>
        writes.forEach((stamp, key) => {
          const at = this.fetchedAt.get(key);
          if (at == null || at < stamp) this.refetch(key);
        }),
    });
    this.docs.intercept({
      base: (key) => (this.writing ? undefined : this.rebases.get(key)?.base),
      apply: (key, doc) => this.overlay(key, doc),
      keys: () => this.rebases.keys(),
    });
    opts.onEpoch((epoch) => this.changeEpoch(epoch));
    opts.onStreamDown(() => {
      this.live = false;
      this.settleAnswered();
    });
    opts.onMissed(() => {
      this.misses++;
      this.settleAnswered();
    });
  }

  private drop(key: Key): void {
    this.undos.delete(key);
    this.reads.delete(key);
    this.fetchedAt.delete(key);
    this.unechoed.delete(key);
    this.stale.delete(key);
    this.release(key);
  }

  private changeEpoch(epoch: number): void {
    this.epoch = epoch;
    this.live = epoch !== 0;
    // A new epoch fetches or discards every cached doc.
    this.stale.clear();
    // The seqs of the reads can come from an earlier boot of the Core.
    for (const [key, reads] of this.reads)
      this.reads.set(key, [{ seq: 0, tick: reads[reads.length - 1].tick }]);
    if (epoch === 0) {
      this.unechoed.clear();
      [...this.rebases.keys()].forEach((key) => this.release(key));
      this.undos.delete(() => true);
      return;
    }
    this.ageUnechoed(epoch);
    // The echoes of applied dispatches may have been lost in the gap.
    this.settleAnswered();
  }

  /**
   * Forgets the entries settled without their echo before the last epoch. The Core
   * sends an echo to each stream open at the time, so it arrives in the epoch in which
   * its entry settled, or in the next one when the stream reopens before the Core sends
   * it.
   */
  private ageUnechoed(epoch: number): void {
    for (const [key, settled] of this.unechoed) {
      for (const [dispatchKey, at] of settled)
        if (at < epoch - 1) settled.delete(dispatchKey);
      if (settled.size === 0) this.unechoed.delete(key);
    }
  }

  /** Settles each entry that the Core applied, without its echo. */
  private settleAnswered(): void {
    for (const [key, r] of [...this.rebases])
      for (const { dispatchKey, echo } of [...r.pending])
        if (echo != null) this.settleUnechoed(key, r, dispatchKey, echo);
  }

  /**
   * Sends actions in order with the document's other dispatches, and applies them to
   * the cached doc until their echo arrives. Unlike dispatch, it sends when the doc is
   * not cached and records no undo entry. When nothing is in flight for the document,
   * the actions go out at once. Otherwise they join the batch that goes out as one
   * dispatch after the in-flight send settles. If the Core refuses a batch of two or
   * more edits, the client retries each one alone, in order. Each lands or fails on its
   * own. A transaction keeps its edits together. When the send resolves, the cached doc
   * also holds the actions that the Core added. Sends nothing for no actions.
   * @throws {Error} if the cached doc cannot hold an action, before any send.
   * @throws {TooLargeError} if the actions are too large to send, before any change. A
   * batch that is too large only with the edits it joined fails after they roll back.
   * @throws {Error} if the send fails, after the actions roll back.
   */
  async send(key: Key, actions: Action[]): Promise<void> {
    if (actions.length === 0) return;
    this.params.send?.check?.(key, actions);
    const made = (): Made<State, Action> => {
      const current = this.docs.get(key);
      return {
        edit: { actions, rollback: destructor.NOOP, remake: made },
        doc:
          current == null
            ? undefined
            : { current, next: this.params.reduce(current, actions).next },
      };
    };
    await this.enqueue(key, made());
  }

  /**
   * Adds an edit to the queue of the document, and sends it at once when nothing is in
   * flight for the document.
   * @throws {Error} if the send fails.
   */
  private async enqueue(
    key: Key,
    made: Made<State, Action> & { pending?: Pending<Action> },
  ): Promise<string | null> {
    const inFlight = this.queues.has(key);
    const queue = map.getOrInsert(this.queues, key, () => ({ waiting: [] }));
    const result = Promise.withResolvers<string | null>();
    this.join(key, queue, made, result);
    if (!inFlight) void this.drain(key, queue);
    return await result.promise;
  }

  // A rollback can queue a new edit. Keep each retry ahead of that batch.
  private join(
    key: Key,
    { waiting }: Queue<State, Action>,
    { edit, doc, pending }: Made<State, Action> & { pending?: Pending<Action> },
    result: PromiseWithResolvers<string | null>,
    refusal?: Error,
  ): void {
    const tail = waiting.at(-1);
    let batch = tail?.refusal == null ? tail : undefined;
    if (batch == null || refusal != null) {
      const at = batch == null ? waiting.length : -1;
      batch = {
        entry: pending ?? this.createPending(),
        members: [],
        refusal,
      };
      waiting.splice(at, 0, batch);
    } else if (pending != null) this.merge(key, pending, batch.entry);
    batch.members.push({ edit, result });
    if (pending != null) return;
    batch.entry.actions.push(...edit.actions);
    if (doc != null) this.track(key, doc.current, batch.entry, doc.next);
  }

  /** Moves the actions of a pending entry to the end of another. */
  private merge(key: Key, from: Pending<Action>, into: Pending<Action>): void {
    into.actions.push(...from.actions);
    const r = this.rebases.get(key);
    if (r == null) return;
    r.pending = r.pending.filter((p) => p !== from && p !== into);
    r.pending.push(into);
    this.write(key, r);
  }

  private async drain(key: Key, queue: Queue<State, Action>): Promise<void> {
    while ((queue.sending = queue.waiting.shift()) != null) {
      const batch = queue.sending;
      const { entry, members } = batch;
      const { actions, dispatchKey } = entry;
      let sent: string | null = null;
      let responseError: Error | undefined;
      try {
        // A remake after a failed send can leave a batch with nothing to send.
        if (actions.length > 0) {
          entry.epoch = this.epoch;
          entry.misses = this.misses;
          const { send } = this.params;
          if (send == null) throw new Error("these documents take no dispatches");
          const added =
            members.length === 1
              ? await send(key, actions, dispatchKey)
              : await send(key, actions, dispatchKey, (err) => {
                  responseError = err;
                });
          sent = dispatchKey;
          this.accept(key, sent, added);
        }
        members.forEach(({ result }) => result.resolve(sent));
      } catch (e) {
        const error = errors.fromUnknown(e);
        // Middleware can fail a different request after this dispatch committed.
        const canSplit =
          sent == null &&
          !batch.confirmed &&
          error === responseError &&
          isRefusal(error);
        this.fail(key, batch, queue, error, canSplit);
      }
    }
    this.queues.delete(key);
  }

  // A rollback restores the state before its edit, so the newest goes first. Keep the
  // doc pending until the remade edits have entries so settled waits for them.
  private fail(
    key: Key,
    failed: Batch<State, Action>,
    queue: Queue<State, Action>,
    error: Error,
    canSplit: boolean,
  ): void {
    const batches = [failed, ...queue.waiting];
    queue.sending = undefined;
    queue.waiting = [];
    batches.toReversed().forEach(revert);
    const keys = batches.map(({ entry }) => entry.dispatchKey);
    this.discard(key, keys, () => {
      let refusal = error;
      // A batch of more edits can be too large when none of them is.
      if (failed.members.length === 1 && TooLargeError.matches(error))
        refusal = failed.members[0].edit.tooLarge?.(error) ?? error;
      for (const batch of batches)
        for (const member of batch.members) {
          if (batch === failed && !canSplit) member.result.reject(refusal);
          else
            this.remake(key, queue, member, batch === failed ? error : batch.refusal);
          member.after?.forEach((apply) => this.atBoundary(key, apply));
        }
    });
  }

  // Makes a queued edit again on the cached doc. With a refusal, the edit goes into a
  // split batch of its own, and rejects with the refusal when nothing is left to make,
  // as it did not land. Without one, it joins next, and resolves when nothing is left
  // to make. An edit that cannot be made again rejects its caller.
  private remake(
    key: Key,
    queue: Queue<State, Action>,
    { edit, result }: Member<State, Action>,
    refusal?: Error,
  ): void {
    let made: Made<State, Action> | null;
    try {
      made = edit.remake();
    } catch (e) {
      result.reject(errors.fromUnknown(e));
      return;
    }
    if (made != null) this.join(key, queue, made, result, refusal);
    else if (refusal != null) result.reject(refusal);
    else result.resolve(null);
  }

  // The rollback restores the stacks, and keeps the remote touches marked since the
  // update.
  private updateUndo(
    key: Key,
    fn: (s: UndoState<Action>) => UndoState<Action>,
  ): destructor.Destructor {
    const prev = this.undos.get(key);
    this.undos.set(key, (s) => fn(s ?? ZERO_UNDO<Action>()));
    return () => {
      const current = this.undos.get(key);
      if (prev == null) this.undos.delete(key);
      else
        this.undos.set(key, {
          ...prev,
          remoteTouched: current?.remoteTouched ?? prev.remoteTouched,
        });
    };
  }

  /**
   * Makes a doc that another writer puts in the table the base of its key, and returns
   * it with the pending entries on top.
   */
  private overlay(key: Key, doc: State): State {
    const r = this.rebases.get(key);
    if (r == null || this.writing) return doc;
    r.base = doc;
    return this.rebuild(key, r);
  }

  /**
   * Returns the base with the pending entries applied. In a plain-object doc, each part
   * equal to the part of the cached doc keeps the identity of that part, so selectors
   * over it stay stable.
   */
  private rebuild(key: Key, r: Rebase<State, Action>): State {
    const next = r.pending.reduce(
      (state, { actions }) => this.params.reduce(state, actions).next,
      r.base,
    );
    // A class doc, such as a channel, can refer back to the client, which deep.reuse
    // cannot walk.
    if (!narrow.isPlainObject(next)) return next;
    return deep.reuse(this.docs.get(key), next);
  }

  private write(
    key: Key,
    r: Rebase<State, Action>,
    origin: query.SetOrigin = "local",
    seq?: number,
  ): void {
    this.set(key, this.rebuild(key, r), origin, seq);
  }

  private set(
    key: Key,
    doc: State,
    origin: query.SetOrigin = "local",
    seq?: number,
  ): void {
    this.markFetch(key);
    this.writing = true;
    try {
      if (origin === "stream") this.docs.mirrorSet(key, doc, seq);
      else this.docs.set(key, doc, seq);
    } finally {
      this.writing = false;
    }
  }

  /**
   * Holds the entry as the last pending entry and writes the doc with it. The next doc
   * applies the entry's latest actions last.
   */
  private track(key: Key, current: State, entry: Pending<Action>, next: State): void {
    const r = map.getOrInsert(this.rebases, key, () => ({
      base: current,
      pending: [],
    }));
    const i = r.pending.indexOf(entry);
    if (i === -1) r.pending.push(entry);
    if (i === -1 || i === r.pending.length - 1) {
      this.set(key, next);
      return;
    }
    // An open transaction sends after the entries behind it, so it moves behind them.
    r.pending.splice(i, 1);
    r.pending.push(entry);
    this.write(key, r);
  }

  /**
   * Applies actions that the Core applied to the base, and removes the pending entry
   * with the dispatch key. When the base cannot hold the actions, it reports the error,
   * keeps the base, and fetches the doc again. Returns whether an entry had the key,
   * and the targets that the actions touched.
   */
  private settle(
    key: Key,
    r: Rebase<State, Action>,
    dispatchKey: string,
    actions: Action[],
    // Applies to a foreign frame. The echo of an entry of this client is local.
    origin: query.SetOrigin = "local",
    seq?: number,
  ): { own: boolean; touched: readonly string[] } {
    const i = r.pending.findIndex((p) => p.dispatchKey === dispatchKey);
    let applied: ReturnType<Reducer<State, Action>> | null = null;
    try {
      applied = this.reduceFrame(r.base, actions);
    } catch (exc) {
      this.params.onError(
        new InternalError("documentChange", { cause: exc, records: this.docs.name }),
      );
      this.refetch(key);
    }
    // The doc already holds the first pending entry. It changes only when the echo
    // carries actions that the entry does not, such as fields the Core derives.
    const held =
      applied != null && i === 0 && deep.equal(r.pending[0].actions, actions);
    if (applied != null) r.base = applied.next;
    if (i !== -1) this.leave(r.pending.splice(i, 1));
    if (held) {
      this.markFetch(key);
      this.docs.stampWrite(key, seq);
      // A list that the Core answered before it applied the entry places the key again.
      this.docs.renotify(key);
    } else this.write(key, r, i === -1 ? origin : "local", seq);
    if (r.pending.length === 0) this.release(key);
    return { own: i !== -1, touched: applied == null ? [] : touchedBy(applied) };
  }

  // Keep staged edits off the document while the queue is rebuilt. An early echo
  // can leave nothing to remove, in which case the document still holds the edits.
  private discard(key: Key, dispatchKeys: string[], remake?: () => void): void {
    const r = this.rebases.get(key);
    const staged: Array<Open<Action>> = [];
    if (r != null) {
      const keys = new Set(dispatchKeys);
      const open = this.transactions.get(key);
      const kept: Array<Pending<Action>> = [];
      const removed: Array<Pending<Action>> = [];
      for (const entry of r.pending)
        if (keys.has(entry.dispatchKey)) removed.push(entry);
        else {
          const tx = open?.find((t) => t.entry === entry);
          if (tx == null) kept.push(entry);
          else staged.push(tx);
        }

      if (removed.length === 0) staged.length = 0;
      else {
        this.leave(removed);
        r.pending = kept;
        this.write(key, r);
      }
    }
    remake?.();
    for (const tx of staged) {
      if (!this.isOpen(key, tx.entry)) continue;
      let current: State, next: State;
      try {
        current = this.cached(key);
        next = this.params.reduce(current, tx.entry.actions).next;
      } catch (exc) {
        tx.error = errors.fromUnknown(exc);
        this.close(key, tx);
        continue;
      }
      this.track(key, current, tx.entry, next);
    }
    if (this.rebases.get(key)?.pending.length === 0) this.release(key);
  }

  /**
   * Marks a pending entry as applied by the Core, and writes the actions that the Core
   * added to the cached doc.
   */
  private accept(key: Key, dispatchKey: string, added: Action[]): void {
    const r = this.rebases.get(key);
    const p = r?.pending.find((p) => p.dispatchKey === dispatchKey);
    if (r == null || p == null) return;
    // A fetch that started before the Core held the doc no longer proves it gone.
    if (p.create === true) this.docs.stampWrite(key);
    const echo = [...p.actions, ...added];
    p.echo = echo;
    if (added.length > 0) {
      const sent = p.actions;
      p.actions = [...echo];
      try {
        this.write(key, r);
      } catch {
        // The settle of the echo reports the error and fetches the doc again.
        p.actions = sent;
      }
    }
    // The echo of a send that started in an earlier epoch, or before a miss, or that
    // the Core answered while the stream was down, can be lost. The go-live after a
    // drop and the reconcile after a miss fetch every doc again, but such a fetch
    // during the send can read the doc before the dispatch.
    if (!this.live || p.epoch !== this.epoch || p.misses !== this.misses) {
      if (this.live) this.refetch(key);
      this.settleUnechoed(key, r, dispatchKey, echo);
      return;
    }
    p.deadline = setTimeout(() => {
      // The stream may have lost other changes to the doc.
      this.refetch(key);
      this.settleUnechoed(key, r, dispatchKey, echo);
    }, ECHO_DEADLINE.milliseconds);
  }

  /** Settles an entry without its echo. The echo drops if it arrives later. */
  private settleUnechoed(
    key: Key,
    r: Rebase<State, Action>,
    dispatchKey: string,
    echo: Action[],
  ): void {
    map.getOrInsert(this.unechoed, key, () => new Map()).set(dispatchKey, this.epoch);
    this.settle(key, r, dispatchKey, echo);
  }

  /**
   * Fetches the doc again, once it holds no pending entry: a fetched doc can already
   * hold a pending entry, which would then apply twice.
   */
  private refetch(key: Key): void {
    if (this.rebases.has(key)) this.stale.add(key);
    else void this.fetch(key);
  }

  private createPending(
    dispatchKey = id.create(),
    actions: Action[] = [],
  ): Pending<Action> {
    return { dispatchKey, actions, epoch: this.epoch, misses: this.misses };
  }

  /**
   * Append an undoable entry to the stack. Filters non-undoable actions,
   * derives the kind, and coalesces with the prior entry if it falls within
   * the configured window with matching kind/targets. Clears redo.
   */
  recordEntry(
    key: Key,
    forward: Action[],
    inverse: Action[],
    targets: readonly string[],
    kindOverride?: string,
  ): destructor.Destructor {
    return this.stackRecorder(
      key,
      kindOverride,
    )({ processed: forward, inverse, targets });
  }

  // A remake keeps the time and tick of the first push and the key that holds it. Its
  // inverse comes from the current doc, so only a touch after the remake makes it
  // stale.
  private stackRecorder(
    key: Key,
    kind?: string,
    opened?: Opened<Action>,
  ): (applied: Applied<Action>) => destructor.Destructor {
    let pushed: Pushed | undefined;
    return ({ processed, inverse, targets }) => {
      if (targets.length === 0) return destructor.NOOP;
      const forward = processed.filter(this.params.isUndoable);
      if (forward.length === 0) return destructor.NOOP;
      const madeAt = ++this.tick;
      const entry: Entry<Action> = {
        key: pushed?.key ?? id.create(),
        forward,
        inverse,
        kind: kind ?? this.params.kindOf(processed),
        ts: pushed?.ts ?? this.params.now(),
        tick: pushed?.tick ?? madeAt,
        madeAt,
        targets,
      };
      const rollback = this.updateUndo(key, (s) => ({
        ...s,
        undo:
          opened == null
            ? pushOnto(
                s.undo,
                entry,
                this.params.coalesceWindow,
                this.params.stackCap,
                pushed != null,
              )
            : gatherOnto(s.undo, entry, opened, this.params.stackCap),
        redo: [],
      }));
      pushed ??= {
        key: this.undos.get(key)?.undo.at(-1)?.key ?? entry.key,
        ts: entry.ts,
        tick: entry.tick,
      };
      return rollback;
    };
  }

  // A remake reverses the original entry or nothing. Only a new reversal skips
  // entries touched by another writer.
  private prepareReversal(
    key: Key,
    side: "undo" | "redo",
    entryKey?: string,
  ): (Reversal<Action> & { entryKey: string }) | null {
    const state = this.undos.get(key);
    if (state == null) return null;
    const stack = state[side];
    let idx = stack.length - 1;
    if (entryKey != null) idx = stack.findLastIndex((e) => e.key === entryKey);
    else {
      const limit = Math.max(0, stack.length - STALE_AUTO_ADVANCE_CAP);
      while (idx >= limit && isStale(state, stack[idx])) idx--;
      if (idx < limit && stack.length > 0) {
        this.updateUndo(key, (s) => ({ ...s, [side]: s[side].slice(0, limit) }));
        return null;
      }
    }
    if (idx < 0) return null;
    const entry = stack[idx];
    const other = side === "undo" ? "redo" : "undo";
    return {
      entryKey: entry.key,
      actions: this.params.inlineDeleted(
        this.params.compact(side === "undo" ? entry.inverse : entry.forward),
      ),
      commit: (applied?: Applied<Action>) => {
        let moved = entry;
        // The undo can remove what another writer put inside the value, such as the
        // channel that a deploy gave an entry, so the redo of path actions brings back
        // what the undo removed.
        if (side === "undo" && applied != null && entry.forward.every(isPathAction))
          moved = { ...entry, forward: applied.inverse };
        if (side === "redo" && applied != null) {
          // The doc can have changed since the edit, so an undo reverses the redo, and
          // only a change after the redo makes it stale.
          const { inverse, targets } = applied;
          const tick = ++this.tick;
          moved = { ...entry, inverse, targets, tick, madeAt: tick };
        }
        return this.updateUndo(key, (s) => ({
          ...s,
          [side]: s[side].slice(0, idx),
          [other]: [...s[other], moved],
        }));
      },
    };
  }

  // Makes the edit on the cached doc and queues its send. Returns false when there is
  // nothing to prepare or the doc isn't cached.
  private async applySend(
    key: Key,
    prepare: (current: State) => Prepared<Action> | null,
  ): Promise<boolean> {
    const made = this.make(key, prepare);
    if (made == null) return false;
    // A no-op has nothing for the server. The stack mutation still runs so undo/redo
    // consume their entry instead of pinning it.
    if (made.doc.next === made.doc.current) return true;
    await this.enqueue(key, made);
    return true;
  }

  // Prepares an edit against the cached doc and runs its stack mutation. Returns null
  // when there is nothing to prepare or the doc isn't cached.
  private make(
    key: Key,
    prepare: (current: State) => Prepared<Action> | null,
  ): Required<Made<State, Action>> | null {
    const current = this.docs.get(key);
    if (current == null) return null;
    const prepared = prepare(current);
    if (prepared == null) return null;
    const { actions } = prepared;
    try {
      this.params.send?.check?.(key, actions);
    } catch (e) {
      const error = errors.fromUnknown(e);
      throw TooLargeError.matches(e) ? (prepared.tooLarge?.(error) ?? error) : error;
    }
    const { next, ...applied } = this.params.reduce(current, actions);
    const rollback = prepared.commit({ processed: actions, ...applied });
    return {
      edit: {
        actions,
        rollback,
        remake: () => this.make(key, prepare),
        tooLarge: prepared.tooLarge,
      },
      doc: { current, next },
    };
  }

  // A queued reversal must still target the same entry after a failed send.
  private reverse(key: Key, side: "undo" | "redo"): Promise<boolean> {
    let entryKey: string | undefined;
    return this.applySend(key, () => {
      const prepared = this.prepareReversal(key, side, entryKey);
      if (prepared == null) return null;
      const dropped = (entryKey = prepared.entryKey);
      return {
        ...prepared,
        tooLarge: (refusal) => this.dropEntry(key, side, dropped, refusal),
      };
    });
  }

  // Drops an entry that can never be sent, so that it does not block the others. The
  // entries below it that share a target need it reversed first, so they go too.
  private dropEntry(
    key: Key,
    side: "undo" | "redo",
    entryKey: string,
    refusal: Error,
  ): Error {
    const state = this.undos.get(key);
    const stack = state?.[side] ?? [];
    const idx = stack.findLastIndex((e) => e.key === entryKey);
    if (state == null || idx === -1) return refusal;
    const targets = new Set(stack[idx].targets);
    const below = stack.slice(0, idx);
    const kept = below.filter((e) => !e.targets.some((t) => targets.has(t)));
    this.updateUndo(key, (s) => ({ ...s, [side]: kept }));
    // An undo or redo skips a stale entry, so it counts neither as lost nor as left.
    const live = (entries: typeof stack) =>
      entries.filter((e) => !isStale(state, e)).length;
    return new ReversalTooLargeError(refusal, live(below) > live(kept), live(kept) > 0);
  }

  /**
   * Apply an action batch to the cached doc and send it to the server, recording an
   * undoable entry unless the options say it is unrecorded. Removes the local apply and
   * rethrows on send failure.
   * @returns true.
   * @throws {NotCachedError} if the doc isn't cached, before any change.
   * @throws {TooLargeError} if the actions are too large to send, before any change. A
   * batch that is too large only with the edits it joined fails after they roll back.
   */
  async dispatch(
    key: Key,
    actions: Action[],
    opts: Options<State, Action> = {},
  ): Promise<boolean> {
    this.cached(key);
    if (actions.length === 0) return true;
    const { preprocess, unrecorded = false } = opts;
    const commit: Prepared<Action>["commit"] = unrecorded
      ? (applied) => this.touchRemote(key, touchedBy(applied), ++this.tick)
      : this.stackRecorder(key);
    let made: Action[] = [];
    const sent = this.applySend(key, (current) => ({
      actions: this.params.encode(
        current,
        preprocess == null ? actions : preprocess(current, actions),
      ),
      commit: (applied) => {
        made = applied.processed;
        return commit(applied);
      },
    }));
    if (!unrecorded && made.length > 0) this.edits.notify({ key, actions: made });
    return await sent;
  }

  private cached(key: Key): State {
    const doc = this.docs.get(key);
    if (doc == null) throw this.notCached(key);
    return doc;
  }

  private notCached(key: Key): NotCachedError {
    return new NotCachedError(`Document ${key} is not cached`);
  }

  /**
   * Encodes actions from the camelCase form of the cached doc into the form that the
   * Core stores, as dispatch does.
   * @throws {NotCachedError} if the doc isn't cached.
   */
  encode(key: Key, actions: Action[]): Action[] {
    return this.params.encode(this.cached(key), actions);
  }

  /**
   * Apply and send the top live undo entry, moving it to the redo stack. Returns false
   * when nothing is undoable. Rolls back and rethrows on send failure.
   * @throws {ReversalTooLargeError} if the entry is too large to send. The doc keeps
   * the change, and the next undo skips the entry and those that touch the same parts.
   * @throws {TooLargeError} if the entry is too large only with the edits it joined. It
   * stays on the stack.
   */
  async undo(key: Key): Promise<boolean> {
    return await this.reverse(key, "undo");
  }

  /** Mirror of {@link undo} for the redo stack. */
  async redo(key: Key): Promise<boolean> {
    return await this.reverse(key, "redo");
  }

  // Dispatches to these keys wait for the create. Even if it fails, the Core can
  // accept the waiting edits when the document already exists.
  private holdCreate(keys: Key[], dispatchKey: string): (accepted: boolean) => void {
    const held: Array<() => void> = [];
    for (const key of keys) {
      if (this.queues.has(key)) continue;
      const queue: Queue<State, Action> = { waiting: [] };
      this.queues.set(key, queue);
      held.push(() => void this.drain(key, queue));
    }
    const tracked = keys.filter((key) => {
      const current = this.docs.get(key);
      if (current == null) return false;
      this.track(
        key,
        current,
        { ...this.createPending(dispatchKey), create: true },
        current,
      );
      return true;
    });
    return (accepted) => {
      for (const key of tracked)
        if (accepted) this.accept(key, dispatchKey, []);
        else this.discard(key, [dispatchKey]);
      held.forEach((drain) => drain());
    };
  }

  /** Returns the keys of the cached docs whose create the Core has not answered. */
  private creating(): Key[] {
    return [...this.rebases]
      .filter(([, r]) => r.pending.some((p) => p.create === true && p.echo == null))
      .map(([key]) => key);
  }

  /**
   * Sends a create for the given keys. The cached docs among them hold their create as
   * pending, so its echo does not revert edits made before the echo arrives. Dispatches
   * to the keys during the send wait for it, then go out in order.
   * @returns what the send returns.
   * @throws {TooLargeError} if the client, the Core or a proxy refuses the create
   * because of its size.
   * @throws {Error} if the send fails. The waiting dispatches still go out after it.
   */
  async create<T>(keys: Key[], send: (dispatchKey: string) => Promise<T>): Promise<T> {
    const dispatchKey = id.create();
    const finish = this.holdCreate(keys, dispatchKey);
    let res: T;
    try {
      res = await send(dispatchKey);
    } catch (e) {
      finish(false);
      throw asTooLarge(e, "change");
    }
    finish(true);
    return res;
  }

  /**
   * Creates the docs, as {@link create} sends a create. The store holds the docs before
   * the send and drops them when it fails, then holds the docs that the Core returns.
   * @param send - Sends the create with the dispatch key, and returns the created docs.
   * @param rollbacks - Undo other changes made for the create when the send fails.
   * @returns the docs that the Core returns.
   */
  async createDocs(
    docs: Array<query.Keyed<Key, State>>,
    { onOptimistic }: query.WriteOptions<State[]>,
    send: (dispatchKey: string) => Promise<Array<query.Keyed<Key, State>>>,
    rollbacks: destructor.Destructor[] = [],
  ): Promise<Array<query.Keyed<Key, State>>> {
    const created = await query.optimistic({
      rollbacks: [...rollbacks, this.docs.set(docs)],
      onOptimistic: () => onOptimistic?.(docs),
      commit: async () =>
        await this.create(
          docs.map(({ key }) => key),
          send,
        ),
    });
    this.docs.set(created);
    return created;
  }

  /**
   * Builds a batch request that creates the docs with the keys, as {@link create} sends
   * a create: the cached docs among them hold the create as pending, and dispatches to
   * the keys wait for the batch.
   * @param payload - Returns the payload of the endpoint for the dispatch key.
   */
  createRequest<P>(
    endpoint: string,
    keys: Key[],
    payload: (dispatchKey: string) => P,
  ): Required<batch.Request<P>> {
    const dispatchKey = id.create();
    let applied = false;
    let finish: (accepted: boolean) => void = destructor.NOOP;
    return {
      endpoint,
      payload: payload(dispatchKey),
      apply: () => {
        // The batch applies again when it commits. Only the first apply holds.
        if (applied) return destructor.NOOP;
        applied = true;
        finish = this.holdCreate(keys, dispatchKey);
        return () => {
          applied = false;
          finish(false);
        };
      },
      applyResponse: () => finish(true),
    };
  }

  /**
   * Builds a batch request that sends actions to the document at the endpoint. Like a
   * dispatch, the cached doc holds them as pending until their echo arrives, but no
   * undo entry records them. When the batch commits, the cached doc also holds the
   * actions that the Core added.
   * @param resZ - The schema of the endpoint's response.
   */
  request<A extends Action>(
    endpoint: string,
    key: Key,
    actions: A[],
    resZ: z.ZodType<{ actions: Action[] }>,
  ): Required<batch.Request<Required<DispatchPayload<Key, A>>>> {
    const entry = this.createPending(id.create(), [...actions]);
    let applied = false;
    return {
      endpoint,
      payload: { key, dispatchKey: entry.dispatchKey, actions },
      apply: () => {
        // The batch applies again when it commits, after the echo may have settled.
        // Only the first apply tracks, so a doc cached mid-batch never waits on an
        // echo that already passed.
        if (applied) return destructor.NOOP;
        applied = true;
        const current = this.docs.get(key);
        if (current == null) return destructor.NOOP;
        entry.epoch = this.epoch;
        entry.misses = this.misses;
        this.track(key, current, entry, this.params.reduce(current, actions).next);
        return () => {
          applied = false;
          this.discard(key, [entry.dispatchKey]);
        };
      },
      applyResponse: (res) => {
        const added = zod.parse(resZ, res, { label: "dispatch response" }).actions;
        this.accept(key, entry.dispatchKey, added);
      },
    };
  }

  /**
   * Stage actions committed atomically as one undoable entry. Each add applies to the
   * cached doc at once, and the staged actions stay pending until the commit settles.
   * @throws {NotCachedError} if the doc isn't cached.
   */
  transaction(key: Key, kind?: string): Transaction<Action> {
    this.cached(key);
    const entry = this.createPending();
    const opened: Opened<Action> = { tick: this.tick };
    this.atBoundary(key, () => {
      opened.below = this.undos.get(key)?.undo.at(-1);
    });
    const { promise: closed, resolve } = Promise.withResolvers<void>();
    const tx: Open<Action> = { entry, closed, resolve };
    map.getOrInsert(this.transactions, key, () => []).push(tx);
    // Set when commit or abort starts, so the caller cannot change a gather that waits.
    let finalized = false;
    // The dispatch key of the entry that sent the committed actions.
    let sent: string | null = null;
    const abort = (): void => {
      if (finalized) return;
      finalized = true;
      this.close(key, tx);
      this.discard(key, [entry.dispatchKey]);
    };
    return {
      error: () => tx.error,
      add: (actions) => {
        if (finalized) throw new Error("transaction finalized");
        if (tx.error != null) throw tx.error;
        const current = this.docs.get(key);
        if (current == null) {
          abort();
          throw this.notCached(key);
        }
        const arr = this.params.encode(current, array.toArray(actions));
        if (arr.length === 0) return;
        const { next } = this.params.reduce(current, arr);
        entry.actions.push(...arr);
        this.track(key, current, entry, next);
        this.edits.notify({ key, actions: arr });
      },
      commit: async ({ gathers = false } = {}) => {
        if (finalized) return false;
        finalized = true;
        // A caller can hold an edit past the end of a gesture, so a gather also waits
        // for the transactions that opened after it.
        const later = gathers ? this.openedAfter(key, tx) : [];
        if (later.length > 0) await Promise.all(later.map((t) => t.closed));
        if (tx.error != null) throw tx.error;
        this.close(key, tx);
        if (entry.actions.length === 0) {
          if (gathers)
            this.atBoundary(key, () => {
              const state = this.undos.get(key);
              if (state == null) return;
              const undo = gatherOnto(state.undo, null, opened, this.params.stackCap);
              if (undo === state.undo) return;
              opened.groupKey ??= undo.at(-1)?.key;
              this.undos.set(key, { ...state, undo });
            });
          return false;
        }
        // The batch that adopts the entry adds to its actions.
        const actions = [...entry.actions];
        // The undo restores the doc without the transaction, so it keeps the edits made
        // while the transaction was open. A transaction that is still open sends after
        // this one, so the undo leaves it out too.
        const r = this.rebases.get(key);
        let applied: ReturnType<Reducer<State, Action>> | undefined;
        try {
          const before =
            r == null
              ? this.cached(key)
              : this.rebuild(key, {
                  ...r,
                  pending: r.pending.filter((p) => p !== entry && !this.isOpen(key, p)),
                });
          applied = this.params.reduce(before, actions);
        } finally {
          // The commit fails before it sends, so the entry must not stay pending.
          if (applied == null) this.discard(key, [entry.dispatchKey]);
        }
        const { inverse, targets } = applied;
        const commit = this.stackRecorder(key, kind, gathers ? opened : undefined);
        const edit: Queued<State, Action> = {
          actions,
          rollback: commit({ processed: actions, inverse, targets }),
          remake: () => this.make(key, () => ({ actions, commit })),
        };
        sent = await this.enqueue(key, { edit, pending: entry });
        return true;
      },
      abort,
      settled: async () => {
        if (sent != null) await this.echoed(key, sent);
        await this.params.applied();
      },
    };
  }

  // A rollback can change the entry below a gesture and the edits it gathers. Repeat
  // both operations at their original positions, even if the preceding edit failed.
  private atBoundary(key: Key, apply: () => void): void {
    const queue = this.queues.get(key);
    const batch = queue?.waiting.at(-1) ?? queue?.sending;
    const last = batch?.members.at(-1);
    if (last != null) (last.after ??= []).push(apply);
    apply();
  }

  private isOpen(key: Key, entry: Pending<Action>): boolean {
    return this.transactions.get(key)?.some((t) => t.entry === entry) === true;
  }

  /** @returns the transactions on the doc that opened after tx and are still open. */
  private openedAfter(key: Key, tx: Open<Action>): Array<Open<Action>> {
    const open = this.transactions.get(key) ?? [];
    const i = open.indexOf(tx);
    return i === -1 ? [] : open.slice(i + 1);
  }

  /** Takes the transaction out of the open list, and ends each wait on it. */
  private close(key: Key, tx: Open<Action>): void {
    const open = (this.transactions.get(key) ?? []).filter((t) => t !== tx);
    if (open.length === 0) this.transactions.delete(key);
    else this.transactions.set(key, open);
    tx.resolve();
  }

  prepareUndo(key: Key): Reversal<Action> | null {
    return this.prepareReversal(key, "undo");
  }

  prepareRedo(key: Key): Reversal<Action> | null {
    return this.prepareReversal(key, "redo");
  }

  markRemoteTouched(key: Key, targets: readonly string[]): destructor.Destructor {
    return this.touchRemote(key, targets, ++this.tick);
  }

  // Marks the targets as touched by another writer at the tick. The rollback takes back
  // only this mark.
  private touchRemote(
    key: Key,
    targets: readonly string[],
    tick: number,
  ): destructor.Destructor {
    // A touch matters only to existing entries, and writing a state would pin the doc.
    if (targets.length === 0 || !this.undos.has(key)) return destructor.NOOP;
    // Only a failed send takes a mark back. With none in flight, the last is enough.
    const inFlight = this.queues.has(key);
    this.updateUndo(key, (s) => {
      const remoteTouched = { ...s.remoteTouched };
      for (const t of new Set(targets)) {
        const ticks = remoteTouched[t] ?? [];
        remoteTouched[t] = [...(inFlight ? ticks : ticks.slice(-1)), tick].sort(
          (a, b) => a - b,
        );
      }
      return { ...s, remoteTouched };
    });
    return () => {
      const s = this.undos.get(key);
      if (s == null) return;
      const remoteTouched = { ...s.remoteTouched };
      for (const t of targets)
        remoteTouched[t] = (remoteTouched[t] ?? []).filter((v) => v !== tick);
      this.undos.set(key, { ...s, remoteTouched });
    };
  }

  /**
   * Whether the cached doc holds a dispatch that the Core has not echoed, a create that
   * it has not echoed, or an open transaction that holds actions.
   */
  hasPending(key: Key): boolean {
    return this.rebases.has(key);
  }

  /**
   * Resolves once the cached doc holds no dispatch that the Core has not echoed, and
   * the cache applied each change that came with those echoes, to any document. It
   * stops waiting for the echo of a dispatch that the Core applied when the change
   * stream goes down or misses changes, when the epoch changes, or when the echo is 10
   * seconds late, so the cache can miss the changes that came with it. An open
   * transaction that holds actions is pending until it commits or aborts.
   */
  async settled(key: Key): Promise<void> {
    if (this.rebases.has(key))
      await new Promise<void>((resolve) => {
        map.getOrInsert(this.settling, key, () => []).push(resolve);
      });
    // The frame that carries an echo can change other documents after this one.
    await this.params.applied();
  }

  /** Ends the echo wait of each entry, which left the pending entries. */
  private leave(entries: Array<Pending<Action>>): void {
    for (const { dispatchKey, deadline } of entries) {
      clearTimeout(deadline);
      this.echoing.get(dispatchKey)?.forEach((resolve) => resolve());
      this.echoing.delete(dispatchKey);
    }
  }

  /** Resolves once the entry with the dispatch key leaves the pending entries. */
  private async echoed(key: Key, dispatchKey: string): Promise<void> {
    const r = this.rebases.get(key);
    if (r?.pending.some((p) => p.dispatchKey === dispatchKey) !== true) return;
    await new Promise<void>((resolve) => {
      map.getOrInsert(this.echoing, dispatchKey, () => []).push(resolve);
    });
  }

  private release(key: Key): void {
    this.leave(this.rebases.get(key)?.pending ?? []);
    this.rebases.delete(key);
    if (this.stale.delete(key)) void this.fetch(key);
    const waiting = this.settling.get(key);
    if (waiting == null) return;
    this.settling.delete(key);
    waiting.forEach((resolve) => resolve());
  }

  /**
   * Apply a remote frame. A frame at or below the seq of the read that the cached doc
   * holds is in the doc already: it removes its pending entry, and marks the targets of
   * another writer at the time the read reached the doc. A frame for an uncached doc
   * applies only when a create heads it. Otherwise the doc is fetched when the frame
   * changes a field that a list reads, or again when a fetch of it in flight predates
   * the frame. A frame whose dispatch key matches a pending entry is that entry's echo:
   * it moves into the base, and the doc changes only if other frames came first. An
   * echo that comes after its entry settled drops. Any other frame applies to the base,
   * under the pending entries, and marks its targets as remote-touched. A frame that
   * fails to apply reports the error and fetches the doc again.
   */
  applyRemote(key: Key, seq: number, dispatchKey: string, actions: Action[]): void {
    this.confirm(key, dispatchKey);
    this.markFetch(key);
    // Until the fetch caches the doc, there is nothing to apply the frame to.
    if (this.fetching.has(key) && this.docs.get(key) == null) return;
    if (seq !== 0) this.dropReads(key, seq);
    if (seq !== 0 && seq <= this.docs.seqOf(key)) {
      this.skipFrame(key, seq, dispatchKey, actions);
      return;
    }
    try {
      // A frame from a Core that predates seqs has seq 0.
      this.applyFrame(key, seq === 0 ? undefined : seq, dispatchKey, actions);
    } catch (exc) {
      this.failRemote(key, exc);
    }
  }

  /**
   * Calls handler with the doc that a large frame of another client makes, before the
   * store holds it. The frame waits for the handler once. When the doc changes in the
   * meantime, the store holds a later one that the handler did not get. A doc with a
   * pending entry gets no call, since the store then makes the doc again with the
   * entry.
   */
  onPrepare(handler: PrepareHandler<State>, key: Key): destructor.Destructor {
    const handlers = map.getOrInsert(this.preparers, key, () => new Set());
    handlers.add(handler);
    return () => {
      handlers.delete(handler);
      if (handlers.size === 0 && this.preparers.get(key) === handlers)
        this.preparers.delete(key);
    };
  }

  private async prepare(
    docs: ReadonlyMap<Key, State>,
    slicer: scheduler.Slicer,
  ): Promise<void> {
    for (const [key, next] of docs)
      for (const handler of [...(this.preparers.get(key) ?? [])]) {
        if (this.rebases.has(key)) break;
        try {
          await handler(next, slicer);
        } catch (exc) {
          // The doc is right without the handler, so the frame still applies.
          this.params.onError(errors.fromUnknown(exc));
        }
      }
  }

  private confirm(key: Key, dispatchKey: string): void {
    const sending = this.queues.get(key)?.sending;
    if (sending?.entry.dispatchKey === dispatchKey) sending.confirmed = true;
  }

  private findSlices(
    base: State,
    actions: Action[],
  ): Slices<State, Action> | undefined {
    return this.slices.find((s) => s.base === base && s.actions === actions);
  }

  private reduceFrame(
    base: State,
    actions: Action[],
  ): ReturnType<Reducer<State, Action>> {
    return (
      this.findSlices(base, actions)?.result() ?? this.params.reduce(base, actions)
    );
  }

  // Reduces the actions a few at a time. The doc shows none of them until the frame
  // applies.
  private async reduceSliced(
    base: State,
    actions: Action[],
    slicer: scheduler.Slicer,
  ): Promise<Slices<State, Action>> {
    let next = base;
    const inverse: Action[][] = [];
    const targets = new Set<string>();
    const touches = new Set<string>();
    let size = SLICE_ACTIONS;
    try {
      for (let start = 0; start < actions.length;) {
        const begun = performance.now();
        const applied = this.params.reduce(next, actions.slice(start, start + size));
        next = applied.next;
        inverse.push(applied.inverse);
        applied.targets.forEach((t) => targets.add(t));
        applied.touches?.forEach((t) => touches.add(t));
        start += size;
        // Each call copies the changed parts of the doc, so few large slices cost less.
        const took = performance.now() - begun;
        if (took < SLICE_MS / 2) size *= 2;
        else if (took > SLICE_MS) size = Math.max(1, Math.floor(size / 2));
        await slicer.pause();
      }
    } catch (exc) {
      const error = errors.fromUnknown(exc);
      const result = (): never => {
        throw error;
      };
      return { base, actions, result };
    }
    const applied = {
      next,
      inverse: inverse.reverse().flat(),
      targets: [...targets],
      touches: [...touches],
    };
    return { base, actions, result: () => applied };
  }

  /**
   * Applies frames as {@link applyFrames} does, after slices that reduce the actions of
   * each one. A local edit during the slices keeps the base of the doc. A fetch or a
   * write with no seq replaces it, and then the frames reduce again. The change of the
   * store redraws what shows the doc, so it gets a task of its own.
   */
  private async applySliced(
    received: Array<Frame<Key, Action>>,
    { parse, parseSliced }: Parsers<Key, Action>,
  ): Promise<void> {
    const { epoch } = this;
    const slicer = new scheduler.Slicer();
    const frames = [...received];
    let paused = false;
    try {
      for (let done = false; !done;) {
        done = true;
        const bases = new Map<Key, State>();
        // The docs that a large frame of another client changes.
        const large = new Map<Key, State>();
        for (const [i, frame] of frames.entries()) {
          const { key, seq, dispatchKey } = frame;
          if (!this.docs.has(key)) continue;
          if ("sample" in frame) {
            done = false;
            try {
              frames[i] = await parseSliced(frame.sample, slicer);
            } catch (exc) {
              this.failRemote(key, exc);
              frames.splice(i, 1);
            }
            break;
          }
          if (seq !== 0 && seq <= this.docs.seqOf(key)) continue;
          // An echo that comes after its edit settled does not apply.
          if (this.unechoed.get(key)?.has(dispatchKey)) continue;
          const base =
            bases.get(key) ?? this.rebases.get(key)?.base ?? this.docs.get(key);
          if (base == null) continue;
          let slices = this.findSlices(base, frame.actions);
          if (slices == null) {
            done = false;
            slices = await this.reduceSliced(base, frame.actions, slicer);
            this.slices.push(slices);
          }
          try {
            const { next } = slices.result();
            bases.set(key, next);
            if (large.has(key) || frame.actions.length > SLICE_ACTIONS)
              large.set(key, next);
          } catch {
            // The frame reports the error when it applies.
          }
        }
        // Once only, so changes of the doc cannot hold the frames back.
        if (done && !paused) {
          paused = true;
          done = false;
          await this.prepare(large, slicer);
          await new scheduler.Slicer(0).pause();
        }
      }
      // A new epoch fetches every cached doc, and can number its frames from the start.
      if (this.epoch === epoch) this.applyFrames(frames, parse);
      else
        frames.forEach(({ key, dispatchKey }) => {
          this.confirm(key, dispatchKey);
          this.markFetch(key);
          if (this.docs.has(key)) this.refetch(key);
        });
    } finally {
      this.slices = [];
    }
  }

  private applyFrames(
    frames: Array<Frame<Key, Action>>,
    parse: Parsers<Key, Action>["parse"],
  ): void {
    this.docs.batch(() =>
      frames.forEach((frame) => {
        const { key, seq, dispatchKey } = frame;
        let { actions } = frame;
        // An earlier frame can create the doc after the skim.
        if ("sample" in frame && this.docs.has(key))
          try {
            ({ actions } = parse(frame.sample));
          } catch (exc) {
            this.failRemote(key, exc);
            return;
          }
        this.applyRemote(key, seq, dispatchKey, actions);
      }),
    );
  }

  private failRemote(key: Key, exc: unknown): void {
    this.params.onError(
      new InternalError("remoteChange", { cause: exc, records: this.docs.name }),
    );
    this.refetch(key);
  }

  // Returns whether a sample, as the Core sent it, edits a doc that the store does not
  // hold and that no list needs.
  private canSkim(sample: unknown): sample is record.Unknown {
    if (!narrow.isObject(sample)) return false;
    const { key, actions } = sample as Partial<Frame<Key, Action>>;
    if (key == null || this.docs.has(key) || !Array.isArray(actions)) return false;
    return !actions.some(
      (action, i) =>
        (i === 0 && (action as { type?: string }).type === "create") ||
        this.params.listed(action),
    );
  }

  private skipFrame(
    key: Key,
    seq: number,
    dispatchKey: string,
    actions: Action[],
  ): void {
    if (this.forgetUnechoed(key, dispatchKey)) return;
    const r = this.rebases.get(key);
    const i = r?.pending.findIndex((p) => p.dispatchKey === dispatchKey) ?? -1;
    if (r != null && i !== -1) {
      // The read replaced the base, so the base holds the entry.
      const shown = this.docs.get(key);
      this.leave(r.pending.splice(i, 1));
      this.write(key, r, "local", seq);
      // The doc already showed the entry, so the write told no one. A read that the
      // Core answered before it applied the entry must learn of it, as in settle.
      if (this.docs.get(key) === shown) this.docs.renotify(key);
      if (r.pending.length === 0) this.release(key);
      return;
    }
    const doc = this.docs.get(key);
    if (doc == null) return;
    // A list that skipped the fetch of the doc reads the write of the frame.
    this.set(key, doc, "stream", seq);
    // The first read that holds the frame, or the last read when a read that left the
    // doc as it was holds it.
    const at = this.reads.get(key)?.[0].tick;
    if (at == null || !this.undos.has(key)) return;
    let targets: readonly string[];
    try {
      targets = touchedBy(this.params.reduce(doc, actions));
    } catch {
      // A later change in the doc can remove what the frame edited.
      return;
    }
    this.touchRemote(key, targets, at);
  }

  // Records a read that wrote the doc. A read at or below the seq of an earlier read
  // holds no frame that the earlier read does not.
  private addRead(key: Key): void {
    const reads = map.getOrInsert(this.reads, key, () => []);
    const seq = this.docs.seqOf(key);
    const tick = ++this.tick;
    if (reads.length === 0 || seq > reads[reads.length - 1].seq)
      reads.push({ seq, tick });
  }

  // Forgets the reads below the seq of a frame, but the last one: later frames have
  // higher seqs.
  private dropReads(key: Key, seq: number): void {
    const reads = this.reads.get(key);
    while (reads != null && reads.length > 1 && reads[0].seq < seq) reads.shift();
  }

  // Forgets an entry that settled without its echo, and returns whether one did.
  private forgetUnechoed(key: Key, dispatchKey: string): boolean {
    const unechoed = this.unechoed.get(key);
    if (unechoed?.delete(dispatchKey) !== true) return false;
    if (unechoed.size === 0) this.unechoed.delete(key);
    return true;
  }

  private applyFrame(
    key: Key,
    seq: number | undefined,
    dispatchKey: string,
    actions: Action[],
  ): void {
    if (this.forgetUnechoed(key, dispatchKey)) return;
    const doc = this.docs.get(key);
    if (doc == null) {
      // Anything but a create predates our knowledge of the doc, so it drops.
      const created = actions.length > 0 ? this.params.createOf(actions[0]) : undefined;
      if (created != null) {
        const { next } = this.params.reduce(created, actions.slice(1));
        this.docs.mirrorSet(key, next, seq);
        return;
      }
      // A fetch of the doc in flight can predate the frame.
      this.docs.stampWrite(key, seq);
      if (actions.some((action) => this.params.listed(action))) void this.fetch(key);
      return;
    }
    const r = this.rebases.get(key);
    if (r == null) {
      const applied = this.reduceFrame(doc, actions);
      this.docs.mirrorSet(key, applied.next, seq);
      this.markRemoteTouched(key, touchedBy(applied));
      return;
    }
    const { own, touched } = this.settle(key, r, dispatchKey, actions, "stream", seq);
    if (!own) this.markRemoteTouched(key, touched);
  }

  // A fetch in flight may answer from before a frame or a write, so it runs again.
  private markFetch(key: Key): void {
    if (this.fetching.has(key)) this.fetching.set(key, true);
  }

  /**
   * Fetches a doc until no frame or write for it comes during the fetch. A doc that
   * holds a pending entry after a fetch is fetched again once it holds none. Never
   * rejects.
   */
  private async fetch(key: Key): Promise<void> {
    if (this.fetching.has(key)) {
      this.fetching.set(key, true);
      return;
    }
    try {
      do {
        this.fetching.set(key, false);
        await this.docs.track(async (since) => {
          this.fetchedAt.set(key, since);
          await this.docs.retrieve([key], { refresh: true });
        });
        if (this.rebases.has(key)) {
          this.stale.add(key);
          return;
        }
      } while (this.fetching.get(key) === true);
    } catch (exc) {
      // A failed fetch repairs nothing.
      this.fetchedAt.delete(key);
      // A deleted or denied doc joins no list. The connection status reports a lost
      // session, and the reconcile after a reconnect or login fetches every doc again.
      if (
        NotFoundError.matches(exc) ||
        AuthError.matches(exc) ||
        isConnectionError(exc)
      )
        return;
      this.params.onError(
        new InternalError("documentFetch", { cause: exc, records: this.docs.name }),
      );
    } finally {
      this.fetching.delete(key);
      // The table reports no skip of a key that it does not hold.
      if (!this.docs.has(key)) this.fetchedAt.delete(key);
    }
  }

  hasUndo(key: Key): boolean {
    const s = this.undos.get(key);
    return (s?.undo.length ?? 0) > 0;
  }

  hasRedo(key: Key): boolean {
    const s = this.undos.get(key);
    return (s?.redo.length ?? 0) > 0;
  }

  onUndoStateChange(callback: () => void, key?: Key): destructor.Destructor {
    return this.undos.subscribe(() => callback(), key);
  }

  /** See {@link Retriever.onEdit}. */
  onEdit(callback: (actions: Action[]) => void, key: Key): destructor.Destructor {
    return this.edits.onChange((edit) => {
      if (edit.key === key) callback(edit.actions);
    });
  }

  /**
   * Builds a channel listener that applies broadcast action frames from the
   * given channel to this controller. Registered via {@link query.Cache.listen}. For a
   * doc that the store does not hold, onChange gets a frame with no actions, unless
   * they create the doc or change a listed field.
   */
  listener(
    channel: string,
    schema: z.ZodType<Frame<Key, Action>>,
  ): Listener<Key, Action> {
    const parse = (sample: unknown): Frame<Key, Action> =>
      zod.parse(schema, caseconv.snakeToCamel(sample, { schema }));
    const parseSliced = async (
      sample: unknown,
      slicer: scheduler.Slicer,
    ): Promise<Frame<Key, Action>> => {
      if (!narrow.isObject(sample) || !("actions" in sample)) return parse(sample);
      const { actions } = sample;
      if (!Array.isArray(actions)) return parse(sample);
      const frame = parse({ ...sample, actions: [] });
      for (const action of actions) {
        frame.actions.push(...parse({ ...sample, actions: [action] }).actions);
        await slicer.pause();
      }
      return frame;
    };
    return {
      channel,
      records: this.docs.name,
      schema,
      skim: (sample): SkimmedFrame<Key, Action> | undefined => {
        if (!this.canSkim(sample)) return undefined;
        const frame = parse({ ...sample, actions: [] });
        // The schema can give the key another form.
        if (this.docs.has(frame.key)) return undefined;
        return { ...frame, sample };
      },
      parseSliced,
      onChange: (frames) => {
        const small = frames.every(
          (frame) =>
            frame.actions.length <= SLICE_ACTIONS &&
            // A fetch can cache the doc after the skim.
            !("sample" in frame && this.docs.has(frame.key)),
        );
        if (small) return this.applyFrames(frames, parse);
        return this.applySliced(frames, { parse, parseSliced });
      },
      onInvalid: (raw) => {
        const keyed = query.keyedZ.safeParse(raw);
        if (keyed.success) this.refetch(keyed.data.key as Key);
      },
    };
  }
}
