// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createAction, type Middleware, type PayloadAction } from "@reduxjs/toolkit";
import {
  type CrudeTimeSpan,
  deep,
  map,
  record,
  scheduler,
  TimeSpan,
} from "@synnaxlabs/x";
import * as z from "zod";

import {
  type Entry,
  openSugaredKV,
  type Read,
  type SugaredKV,
} from "@/session/persist/kv";
import { Runtime } from "@/session/runtime";

// On desktop this names session.json inside the tauri local app data directory: on
// macOS ~/Library/Application Support/com.synnaxlabs.dev, on Windows
// %LOCALAPPDATA%/com.synnaxlabs.dev. In the browser it names an IndexedDB database.
const STORE_NAME = "session";

/**
 * The scope state is persisted under. State partitions into three scopes:
 * global, per-Core, and per-Core-per-project.
 */
export interface Context {
  core?: string;
  project?: string;
}

const contextsEqual = (a: Context, b: Context): boolean =>
  a.core === b.core && a.project === b.project;

export interface KVOpener {
  (base: string): SugaredKV;
}

/** Strips state that must not reach disk, returning what gets written. */
export type ExcludeFn<S extends object> = (state: S) => S;

/** Keeps secrets of the global slices in a secret store, not in the session file. */
export interface Vault<S extends object> {
  /**
   * Removes the secrets from the state, or from some of its slices. A secret that came
   * from the session file stays until the secret store holds it.
   */
  strip: <P extends Partial<S>>(state: P) => P;
  /**
   * Resolves the state with its secrets. Secrets that an earlier release left in the
   * state move to the secret store first.
   * @throws if the secret store cannot be read or written.
   */
  open: (state: S) => Promise<S>;
  /**
   * Stores the secrets of the state when they changed.
   * @throws if the secret store cannot be written.
   */
  write: (state: S) => Promise<void>;
  /**
   * Deletes every stored secret.
   * @throws if the secret store cannot be written.
   */
  clear: () => Promise<void>;
}

type SliceKey<S extends object> = keyof S & string;

/**
 * The slices of one partition scope, each under the schema its bytes are parsed
 * through on read. Declaring the schema beside the scope rather than in a separate
 * table is what makes an unvalidated persisted slice unrepresentable.
 */
export type SliceSchemas<S extends object> = {
  [K in SliceKey<S>]?: z.ZodType<S[K]>;
};

/** A slice keying its state by window, which is what a lens splits. */
export interface Windowed {
  /** The schema version of the slice, which a window partition keeps. */
  version?: number;
  windows: Record<string, unknown>;
}

/**
 * How a window-scoped slice splits across the windows it holds state for. The store
 * supplies one, so persistence never assumes anything about a slice beyond the record
 * a window scope already implies.
 */
export interface Lens {
  /** The slice narrowed to one window, which is what that window's partition stores. */
  narrow: (slice: Windowed, key: string) => Windowed;
  /**
   * The slice's shared remainder: every field but the windows record, which the
   * project partition stores once for all windows.
   */
  shared: (slice: Windowed) => Windowed;
  /** Folds a window's stored slice back into the one being composed. */
  widen: (into: Windowed, from: Windowed) => Windowed;
}

// A window scope is the store's promise that the slices in it key state by window. S
// carries no such constraint, so these three are where that promise is taken at its
// word, and the only place a slice is treated as anything but opaque.
const narrowTo = <S extends object, K extends SliceKey<S>>(
  lens: Lens,
  slice: S[K],
  window: string,
): S[K] => lens.narrow(slice as Windowed, window) as S[K];

const sharedOf = <S extends object, K extends SliceKey<S>>(
  lens: Lens,
  slice: S[K],
): S[K] => lens.shared(slice as Windowed) as S[K];

const widenInto = <S extends object, K extends SliceKey<S>>(
  lens: Lens,
  into: S[K],
  from: S[K],
): S[K] => lens.widen(into as Windowed, from as Windowed) as S[K];

/**
 * Where each slice lives on disk. Every slice of S appears in exactly one scope or
 * in transient; {@link open} throws when one is missing, so adding a slice to the
 * store forces a decision about its durability.
 */
export interface Scopes<S extends object> {
  global: SliceSchemas<S>;
  core: SliceSchemas<S>;
  project: SliceSchemas<S>;
  /**
   * Slices split through {@link Config.lens}: one partition per window for the
   * windows record, with every other field stored in the project partition.
   */
  window: SliceSchemas<S>;
  /** Slices deliberately never written. */
  transient: Array<SliceKey<S>>;
}

const scopeKeys = <S extends object>(scope: SliceSchemas<S>): Array<SliceKey<S>> =>
  record.keys(scope);

/**
 * @throws {Error} if a slice of S is in no scope and not declared transient, or is
 * in more than one scope.
 */
const validateScopes = <S extends object>(initial: S, scopes: Scopes<S>): void => {
  const { global, core, project, window, transient } = scopes;
  const declared = [
    ...scopeKeys(global),
    ...scopeKeys(core),
    ...scopeKeys(project),
    ...scopeKeys(window),
    ...transient,
  ];
  const seen = new Set<string>();
  const duplicated = declared.filter((key) => {
    if (seen.has(key)) return true;
    seen.add(key);
    return false;
  });
  if (duplicated.length > 0)
    throw new Error(`slices declared in more than one scope: ${duplicated.join(", ")}`);
  const missing = Object.keys(initial).filter((key) => !seen.has(key));
  if (missing.length > 0)
    throw new Error(
      `slices in no persistence scope: ${missing.join(", ")}. Add each to a scope with its schema, or to transient.`,
    );
  // A window partition stores a slice narrowed to its windows record alone, so a
  // field without a schema default would make every window partition unreadable.
  const defaultless = scopeKeys(window).filter(
    (key) => window[key] == null || !z.validate(window[key], { windows: {} }),
  );
  if (defaultless.length > 0)
    throw new Error(
      `window-scoped slices whose schemas reject a bare windows record: ${defaultless.join(", ")}. Give every field outside windows a default.`,
    );
};

export interface Config<S extends object> {
  initial: S;
  scopes: Scopes<S>;
  /** getContext reads the partition scope from state. */
  getContext: (state: S) => Context;
  /** getWindows names the windows the session is running, one partition each. */
  getWindows?: (state: S) => string[];
  /** How window-scoped slices split across windows. Required for that scope. */
  lens?: Lens | null;
  exclude?: Array<ExcludeFn<S>>;
  /** Holds the secrets of the state. Without one, they go to the session file. */
  vault?: Vault<S>;
  /**
   * Carries the previous release's state over the first time the store is opened.
   * Consulted only while the store is still empty, so it never overwrites what this
   * release has written.
   */
  migrate?: () => Promise<Partial<S>>;
  openKV?: KVOpener;
  debounceInterval?: CrudeTimeSpan;
  /**
   * Receives each storage failure the session recovers from. Defaults to console.error.
   */
  onError?: (error: Error) => void;
  /** Reloads the page after a revert or clear. Defaults to window.location.reload. */
  reload?: () => void;
}

export const revertState = createAction("persist/revertState");
export const clearState = createAction("persist/clearState");
const flushState = createAction("persist/flush");
const clearVault = createAction("persist/clearVault");
/**
 * Replaces the swapped slices wholesale when the session context changes.
 * Dispatched by the persistence middleware, applied by a root reducer wrapper.
 */
export const hydrate = createAction<object>("persist/hydrate");

/**
 * Narrows an action to a hydrate carrying S's persisted slices. The payload is
 * whatever {@link open} loaded for the same S, so the root reducer wrapper for
 * a store reads its own slices back.
 */
export const matchHydrate = <S extends object>(
  action: unknown,
): action is PayloadAction<Partial<S>> => hydrate.match(action);
/**
 * Marks the start of a partition swap. Between this and the closing hydrate
 * (or endSwap on failure) the store holds the outgoing context's slices.
 */
export const beginSwap = createAction("persist/beginSwap");
/** Clears the swap mark when a failed swap will never hydrate. */
export const endSwap = createAction("persist/endSwap");
/**
 * Deletes everything stored under a Core partition key: the partition itself and the
 * project partitions beneath it. Dispatched when nothing can reach that state again.
 */
export const purge = createAction<string>("persist/purge");
/**
 * Marks the store unwritable. The platform refuses it outright — a cross-origin
 * frame, private browsing on an older engine, an exhausted quota — so the session
 * runs but will not survive a reload.
 */
export const storeUnavailable = createAction("persist/storeUnavailable");
export type Action = ReturnType<
  | typeof revertState
  | typeof clearState
  | typeof flushState
  | typeof clearVault
  | typeof hydrate
  | typeof beginSwap
  | typeof endSwap
  | typeof purge
  | typeof storeUnavailable
>;

/** Slots kept per partition before the ring wraps. */
const HISTORY_LENGTH = 4;

const nextSlot = (s: number): number => (s + 1) % HISTORY_LENGTH;
const prevSlot = (s: number): number => (s - 1 + HISTORY_LENGTH) % HISTORY_LENGTH;

const slotPointerZ = z.object({
  slot: z
    .number()
    .int()
    .min(0)
    .max(HISTORY_LENGTH - 1),
});

/** Maps a slice to the part of it a partition stores. */
type SliceTransform<S extends object> = (
  key: SliceKey<S>,
  slice: S[SliceKey<S>],
) => S[SliceKey<S>];

/**
 * A group of slices stored under one key prefix, with a bounded ring of slots
 * behind a pointer key. Owns how the group's bytes round-trip: ring advancement,
 * parsing on read, and stepping the pointer back on revert. The slot pointer is
 * unrelated to the schema version each slice carries in its own value.
 */
class Partition<S extends object> {
  private readonly db: SugaredKV;
  private readonly base: string;
  private readonly schemas: SliceSchemas<S>;
  /** Maps each slice to the part of it this partition stores. */
  private readonly transform: SliceTransform<S> | null;
  /** The state a session starts from, as a save would store it. */
  private readonly initial: S;
  /**
   * The slices this tab last read or saved, so an idle partition is left alone. The
   * ring can hold newer ones from another browser tab. Null before the first read and
   * after a revert, when a save writes every slice.
   */
  private committed: Partial<S> | null = null;
  private staged: Partial<S> | null = null;
  private readonly onError: (error: Error) => void;

  constructor(
    db: SugaredKV,
    base: string,
    schemas: SliceSchemas<S>,
    transform: SliceTransform<S> | null,
    initial: S,
    onError: (error: Error) => void,
  ) {
    this.db = db;
    this.base = base;
    this.schemas = schemas;
    this.transform = transform;
    this.initial = initial;
    this.onError = onError;
  }

  /**
   * Read the slices at the current ring slot. A slice whose stored bytes fail its
   * schema is dropped, leaving the caller to fall back to its initial state.
   */
  async read(): Promise<Partial<S>> {
    const out: Partial<S> = {};
    const slot = (await this.readSlot()) ?? 0;
    const data = (await this.db.get(this.stateKey(slot))) as Partial<S> | null;
    // Committed starts as the bytes in the ring, not their parse: parsing fills
    // defaults staging strips back out, and comparing across that gap would rewrite
    // an idle partition every launch.
    const committed: Partial<S> = {};
    this.committed = committed;
    if (data == null) return out;
    this.keys().forEach((key) => {
      const raw = data[key];
      if (raw == null) return;
      committed[key] = raw;
      const parsed = this.schemas[key]?.safeParse(raw);
      if (parsed?.success !== true)
        return this.onError(
          new Error(`discarding stored slice ${key}: it does not match its schema`, {
            cause: parsed?.error,
          }),
        );
      out[key] = parsed.data;
    });
    return out;
  }

  /**
   * Takes the state's slices as the next ones to save.
   * @returns false when this tab has nothing new to save, so an idle partition is left
   * alone and the ring holds sessions rather than the last second of writes.
   */
  stage(state: S): boolean {
    // What an earlier failed write staged never reached the ring.
    this.staged = null;
    const data = this.stored(state);
    if (this.committed != null && deep.equal(this.committed, data)) return false;
    this.staged = data;
    return true;
  }

  /**
   * The entries that put the staged slices in the next ring slot and move the pointer
   * onto it. A slice this tab did not change keeps the value in the ring, which another
   * browser tab may have saved. The caller writes the entries in the same
   * {@link SugaredKV.update} it reads in, then calls {@link commit}.
   * @throws {Error} if the store refuses a read.
   */
  async entries(read: Read): Promise<Entry[]> {
    const { committed, staged } = this;
    if (staged == null) return [];
    const current = await this.readSlot(read);
    const value = { ...staged };
    if (committed != null && current != null) {
      const latest = (await read(this.stateKey(current))) as Partial<S> | null;
      // The tab started from the initial value of a slice the ring did not hold.
      const initial = this.stored(this.initial);
      this.keys().forEach((key) => {
        const unchanged = deep.equal(committed[key] ?? initial[key], staged[key]);
        if (unchanged && latest?.[key] != null) value[key] = latest[key];
      });
    }
    const slot = current == null ? 0 : nextSlot(current);
    return [
      { key: this.stateKey(slot), value },
      { key: this.slotKey(), value: { slot } },
    ];
  }

  /** Marks the staged slices as saved. */
  commit(): void {
    if (this.staged == null) return;
    this.committed = this.staged;
    this.staged = null;
  }

  /**
   * Step the ring pointer back one slot, and delete the slot it leaves.
   * @returns false when the slot behind holds nothing, leaving the pointer alone.
   */
  async revert(): Promise<boolean> {
    const left = (await this.readSlot()) ?? 0;
    const slot = prevSlot(left);
    if ((await this.db.get(this.stateKey(slot))) == null) return false;
    this.committed = null;
    await this.db.setMany([{ key: this.slotKey(), value: { slot } }]);
    // Once the ring wraps, the slot behind the oldest one is the newest.
    await this.db.deleteMany([this.stateKey(left)]);
    return true;
  }

  /**
   * Removes the secrets that an earlier release wrote to any slot of the ring.
   * @throws {Error} if the store refuses a read or the write.
   */
  async scrub(strip: Vault<S>["strip"]): Promise<void> {
    const entries: Entry[] = [];
    for (let slot = 0; slot < HISTORY_LENGTH; slot++) {
      const key = this.stateKey(slot);
      const data = (await this.db.get(key)) as Partial<S> | null;
      if (data == null) continue;
      const value = strip(data);
      if (value !== data) entries.push({ key, value });
    }
    if (entries.length > 0) await this.db.setMany(entries);
    if (this.committed != null) this.committed = strip(this.committed);
  }

  private keys(): Array<SliceKey<S>> {
    return record.keys(this.schemas);
  }

  /** The parts of the state's slices that this partition stores. */
  private stored(state: S): Partial<S> {
    const out: Partial<S> = {};
    this.keys().forEach((key) => {
      const slice = state[key];
      out[key] = this.transform == null ? slice : this.transform(key, slice);
    });
    return out;
  }

  /** Every key the partition occupies, for deleting it whole. */
  occupied(): string[] {
    const slots = Array.from({ length: HISTORY_LENGTH }, (_, slot) =>
      this.stateKey(slot),
    );
    return [...slots, this.slotKey()];
  }

  private stateKey(slot: number): string {
    return `${this.base}.${slot}`;
  }

  private slotKey(): string {
    return `${this.base}.slot`;
  }

  /**
   * The slot the pointer names, or null when the ring has never been written or the
   * pointer is corrupt.
   * @throws {Error} if the store refuses the read.
   */
  private async readSlot(
    read: Read = async (key) => await this.db.get(key),
  ): Promise<number | null> {
    const stored = slotPointerZ.safeParse(await read(this.slotKey()));
    return stored.success ? stored.data.slot : null;
  }
}

/** Clear the entire store and reload the page. */
export const hardClearAndReload = () => {
  if (!Runtime.isMainWindow()) return;
  openSugaredKV(STORE_NAME)
    .clear()
    .catch((err: unknown) => {
      console.error("failed to clear store during hard reload", err);
    })
    .finally(() => window.location.reload());
};

/** Persists the redux store state to disk, partitioned by session context. */
class Engine<S extends object> {
  /** The context {@link initialState} was composed for. */
  context: Context;
  /** The composed global + Core + project state read on open. */
  initialState: S;
  /** Whether composing state on open failed outright. */
  unreadable = false;
  readonly onError: (error: Error) => void;
  readonly reload: () => void;

  private readonly db: SugaredKV;
  private readonly partitions = new Map<string, Partition<S>>();
  private readonly initial: S;
  /** The initial state, as a save would store it. */
  private readonly initialSaved: S;
  private readonly scopes: Scopes<S>;
  /** The project partition's schemas: its own slices plus window-slice remainders. */
  private readonly projectSchemas: SliceSchemas<S>;
  private readonly sharedTransform: SliceTransform<S> | null;
  private readonly getContext: (state: S) => Context;
  private readonly getWindows: (state: S) => string[];
  private readonly lens: Lens | null;
  private readonly exclude: Array<ExcludeFn<S>>;
  private readonly vault?: Vault<S>;
  // Whether the file can still hold a secret that the vault now has.
  private scrubbed = false;
  private readonly migrate?: () => Promise<Partial<S>>;

  /**
   * Opens an engine over the persisted store and composes the state it holds for the
   * context it finds.
   */
  static async open<S extends object>(config: Config<S>): Promise<Engine<S>> {
    const engine = new Engine(config);
    await engine.compose();
    return engine;
  }

  private constructor({
    initial,
    scopes,
    getContext,
    getWindows = () => [],
    lens = null,
    exclude = [],
    vault,
    migrate,
    openKV = openSugaredKV,
    onError = console.error,
    reload = () => window.location.reload(),
  }: Config<S>) {
    this.initial = deep.copy(initial);
    this.scopes = scopes;
    this.getContext = getContext;
    this.getWindows = getWindows;
    this.lens = lens;
    // A window-scoped slice's fields outside its windows record are shared by every
    // window, so the project partition stores that remainder under the slice's own
    // key.
    if (lens == null) {
      this.projectSchemas = scopes.project;
      this.sharedTransform = null;
    } else {
      this.projectSchemas = { ...scopes.project, ...scopes.window };
      this.sharedTransform = (key, slice) =>
        key in scopes.window ? sharedOf<S, SliceKey<S>>(lens, slice) : slice;
    }
    this.exclude = exclude;
    this.vault = vault;
    const saved = this.persisted(initial);
    this.initialSaved = vault?.strip(saved) ?? saved;
    this.migrate = migrate;
    this.onError = onError;
    this.reload = reload;
    this.db = openKV(STORE_NAME);
    this.initialState = deep.copy(initial);
    this.context = getContext(this.initialState);
  }

  /**
   * Persist the state's partitions under the given context's keys, as one write. Every
   * partition the context reaches commits together, so a reader never sees one scope
   * of a session without the others.
   * @returns the error of a vault that refused the secrets, or null. The rest of the
   * state is saved, and the next save tries the vault again.
   * @throws {Error} if the store rejects the write.
   */
  async persist(rawState: S, context: Context): Promise<Error | null> {
    const unlocked = this.persisted(rawState);
    const refused = await this.lock(unlocked);
    const state = this.vault?.strip(unlocked) ?? unlocked;
    const partitions = [
      ...this.activePartitions(context),
      ...this.windowPartitions(context, state),
    ];
    const changed = partitions.filter((partition) => partition.stage(state));
    const closed = this.closedWindows(context, state);
    const stale = closed.flatMap((base) => this.partitions.get(base)?.occupied() ?? []);
    if (changed.length === 0 && stale.length === 0) return refused;
    try {
      if (changed.length > 0)
        await this.db.update(async (read) => {
          const entries: Entry[] = [];
          for (const partition of changed)
            entries.push(...(await partition.entries(read)));
          return entries;
        });
      if (stale.length > 0) await this.db.deleteMany(stale);
    } catch (err) {
      throw new Error("failed to write the session state", { cause: err });
    }
    changed.forEach((partition) => partition.commit());
    closed.forEach((base) => this.partitions.delete(base));
    return refused;
  }

  /** A copy of the state without the fields that no save keeps. */
  private persisted(state: S): S {
    return this.exclude.reduce((out, exclude) => exclude(out), deep.copy(state));
  }

  /**
   * Load the Core and project (or project-only) slices for the target context,
   * defaulting unvisited partitions to their initial slices. When includeCore is
   * true the target project is re-derived from the loaded Core partition, unless
   * projectPicked is true: then the project in context stays.
   */
  async loadSwap(
    state: S,
    context: Context,
    includeCore: boolean,
    projectPicked: boolean,
  ): Promise<Partial<S>> {
    const out: Partial<S> = {};
    let project = context.project;
    if (includeCore) {
      const coreSlices =
        context.core == null ? {} : await this.core(context.core).read();
      this.fill(out, this.scopes.core, coreSlices);
      if (projectPicked)
        // A stored slice that names another project would undo the pick.
        scopeKeys(this.scopes.core).forEach((key) => {
          if (this.getContext({ ...state, [key]: out[key] }).project !== project)
            out[key] = state[key];
        });
      // The target Core's partition records which project was last active.
      else project = this.getContext({ ...state, ...out }).project;
    }
    const projectSlices =
      context.core == null || project == null
        ? {}
        : await this.project(context.core, project).read();
    this.fill(out, this.scopes.project, projectSlices);
    // Window slices seed from their shared remainder in the project partition, then
    // fold in each window partition's entry.
    this.fill(out, this.scopes.window, projectSlices);
    const target = { ...state, ...out };
    const windowSlices =
      project == null ? {} : await this.readWindows({ ...context, project }, target);
    Object.assign(out, windowSlices);
    return out;
  }

  /**
   * Step the innermost active partition holding history back one version. Only that
   * one moves: the partitions outside it name the session's context, and stepping
   * those back would move the session somewhere else instead of undoing its state.
   */
  async revert(context: Context, state: S): Promise<void> {
    let reverted = false;
    for (const partition of this.windowPartitions(context, state))
      reverted = (await partition.revert()) || reverted;
    if (reverted) return;
    for (const partition of this.activePartitions(context).reverse())
      if (await partition.revert()) return;
  }

  /** Clear the entire store, and the vault. */
  async clear(): Promise<void> {
    this.partitions.clear();
    await this.db.clear();
    await this.clearVault();
  }

  /**
   * Delete every stored secret, also one that this run could not read.
   * @throws {Error} if the vault refuses.
   */
  async clearVault(): Promise<void> {
    try {
      await this.vault?.clear();
    } catch (err) {
      throw new Error("failed to clear the secret store", { cause: err });
    }
  }

  /**
   * Delete the Core partition stored under the key, and every project partition under
   * it.
   * @throws {Error} if the store refuses the read or a delete.
   */
  async purge(core: string): Promise<void> {
    const owned = (base: string): boolean =>
      base === `core.${core}` ||
      base.startsWith(`project.${core}.`) ||
      base.startsWith(`window.${core}.`);
    const stale = (await this.db.keys()).filter((key) =>
      owned(key.slice(0, key.lastIndexOf("."))),
    );
    await this.db.deleteMany(stale);
    for (const base of this.partitions.keys())
      if (owned(base)) this.partitions.delete(base);
  }

  // The global partition names the selected Core, whose partition names the active
  // project, whose partition holds the workspace.
  private async compose(): Promise<void> {
    const state = deep.copy(this.initial);
    try {
      Object.assign(state, await this.readMigrated());
      Object.assign(state, await this.global().read());
      Object.assign(state, await this.unlock(state));
      const { core } = this.getContext(state);
      if (core != null) Object.assign(state, await this.core(core).read());
      const context = this.getContext(state);
      if (context.core != null && context.project != null) {
        Object.assign(state, await this.project(context.core, context.project).read());
        // The project partition holds the window bookkeeping, so the windows a session
        // is running are only known once it has been read.
        Object.assign(state, await this.readWindows(context, state));
      }
      this.context = context;
    } catch (err) {
      // A platform that refuses storage outright must not stop the app booting. The
      // session runs from its initial state; the middleware tells the user it will
      // not be saved.
      this.onError(new Error("failed to read the session store", { cause: err }));
      this.unreadable = true;
    }
    this.initialState = state;
  }

  // A failure leaves the file as it is, so a secret that could not move is not lost.
  private async unlock(state: S): Promise<S> {
    if (this.vault == null) return state;
    try {
      const unlocked = await this.vault.open(state);
      await this.scrub(this.vault);
      return unlocked;
    } catch (err) {
      this.onError(new Error("failed to open the secret store", { cause: err }));
      return state;
    }
  }

  private async lock(state: S): Promise<Error | null> {
    if (this.vault == null) return null;
    try {
      await this.vault.write(state);
      await this.scrub(this.vault);
      return null;
    } catch (err) {
      const refused = new Error("failed to write the secret store", { cause: err });
      this.onError(refused);
      return refused;
    }
  }

  private async scrub(vault: Vault<S>): Promise<void> {
    if (this.scrubbed) return;
    await this.global().scrub(vault.strip);
    this.scrubbed = true;
  }

  /**
   * The previous release's slices, or nothing when the store already holds a session.
   */
  private async readMigrated(): Promise<Partial<S>> {
    if (this.migrate == null) return {};
    try {
      if ((await this.db.length()) > 0) return {};
      return await this.migrate();
    } catch (err) {
      this.onError(
        new Error("failed to carry the previous release's state over", { cause: err }),
      );
      return {};
    }
  }

  private global(): Partition<S> {
    return this.partition("global", this.scopes.global);
  }

  private core(key: string): Partition<S> {
    return this.partition(`core.${key}`, this.scopes.core);
  }

  private project(core: string, project: string): Partition<S> {
    return this.partition(
      `project.${core}.${project}`,
      this.projectSchemas,
      this.sharedTransform,
    );
  }

  private window(core: string, project: string, key: string): Partition<S> {
    const { lens } = this;
    if (lens == null)
      throw new Error("the window scope needs a lens to split its slices");
    return this.partition(
      `window.${core}.${project}.${key}`,
      this.scopes.window,
      (_, slice) => narrowTo<S, SliceKey<S>>(lens, slice, key),
    );
  }

  /**
   * The bases of window partitions this engine holds whose windows are gone. Window
   * keys are minted fresh per open, so a partition left behind is one the store
   * carries forever.
   */
  private closedWindows(context: Context, state: S): string[] {
    const { core, project } = context;
    if (core == null || project == null) return [];
    const prefix = `window.${core}.${project}.`;
    const live = new Set(this.getWindows(state).map((key) => `${prefix}${key}`));
    return [...this.partitions.keys()].filter(
      (base) => base.startsWith(prefix) && !live.has(base),
    );
  }

  /** One partition per window the session is running, under the given context. */
  private windowPartitions(context: Context, state: S): Array<Partition<S>> {
    const { core, project } = context;
    if (core == null || project == null) return [];
    return this.getWindows(state).map((key) => this.window(core, project, key));
  }

  /**
   * Reads every window partition the state names, folding each into the slice's
   * shared remainder already composed on the state.
   */
  private async readWindows(context: Context, state: S): Promise<Partial<S>> {
    const out: Partial<S> = {};
    scopeKeys(this.scopes.window).forEach((key) => {
      out[key] = deep.copy(state[key]);
    });
    for (const partition of this.windowPartitions(context, state)) {
      const read = await partition.read();
      scopeKeys(this.scopes.window).forEach((key) => {
        const value = read[key];
        const into = out[key];
        if (value == null || into == null || this.lens == null) return;
        out[key] = widenInto<S, typeof key>(this.lens, into, value);
      });
    }
    return out;
  }

  // Partitions are held rather than rebuilt so each one remembers what it committed
  // and can skip a write that would change nothing.
  private partition(
    base: string,
    schemas: SliceSchemas<S>,
    transform: SliceTransform<S> | null = null,
  ): Partition<S> {
    return map.getOrInsert(
      this.partitions,
      base,
      () =>
        new Partition(
          this.db,
          base,
          schemas,
          transform,
          this.initialSaved,
          this.onError,
        ),
    );
  }

  /** The partitions the given context reaches: global, then Core, then project. */
  private activePartitions({ core, project }: Context): Array<Partition<S>> {
    const out = [this.global()];
    if (core == null) return out;
    out.push(this.core(core));
    if (project != null) out.push(this.project(core, project));
    return out;
  }

  private fill(out: Partial<S>, scope: SliceSchemas<S>, data: Partial<S>): void {
    scopeKeys(scope).forEach((key) => {
      out[key] = data[key] ?? deep.copy(this.initial[key]);
    });
  }
}

const PERSIST_DEBOUNCE = TimeSpan.milliseconds(250);

/**
 * Saves every change dispatched so far without waiting out the debounce, and resolves
 * once storage holds them. During a session swap it saves nothing and resolves once the
 * swap is done. After a failed swap it saves only the global slices. From a revert or
 * clear to the reload it saves nothing, and resolves once the revert or clear is done.
 * Only the main window persists: elsewhere, and in a store without persistence, it
 * resolves at once.
 * @throws {Error} if the write fails, or if the secret store refuses the secrets.
 */
export const flush = async (dispatch: (action: Action) => unknown): Promise<void> => {
  // The persisting middleware answers this action with its write.
  await dispatch(flushState());
};

/**
 * Deletes every secret from the secret store, also one that this run could not read,
 * and resolves once they are gone. Clear them from the state first, or the next save
 * stores them again. Outside the main window, and in a store without persistence, it
 * does nothing.
 * @throws {Error} if the secret store refuses.
 */
export const clearSecrets = async (
  dispatch: (action: Action) => unknown,
): Promise<void> => {
  // The persisting middleware answers this action with its delete.
  await dispatch(clearVault());
};

/**
 * Creates a middleware that persists the redux store state to the given engine after an
 * action is dispatched, and swaps the Core and project partitions when the (Core,
 * project) context changes: the outgoing context flushes under its own keys, the
 * target's partitions load, and a single hydrate action applies them. Nothing else is
 * saved while the swap is in flight, so a change made then is lost. A failed swap stays
 * in flight, and until a later swap hydrates only the global slices are saved. A revert
 * or clear runs behind every queued write, and nothing is saved after it until the
 * reload, or until it fails.
 */
const createMiddleware = <S extends object>(
  engine: Engine<S>,
  getContext: (state: S) => Context,
  debounceInterval: CrudeTimeSpan = PERSIST_DEBOUNCE,
): Middleware<record.Unknown> => {
  let current = engine.context;
  // Concurrent switches race: a slow stale swap hydrating last would clobber
  // the newer context's slices, so only the latest generation may hydrate.
  let swapGen = 0;
  // The swap in flight, or null. While one is, `current` names a context whose slices
  // the store does not hold yet, so no Core or project slice is saved until a swap
  // hydrates.
  let swap: { includeCore: boolean; failed: boolean } | null = null;
  // The context saves go under, or null while a swap loads. A failed swap leaves the
  // store's swapped slices in no context, so only the global partition is saved.
  const saveContext = (): Context | null => {
    if (swap == null) return current;
    return swap.failed ? {} : null;
  };
  // Everything the store writes runs in turn. A swap flushes the partition it leaves,
  // so a purge of that partition has to wait behind it or the keys come back.
  let queue: Promise<unknown> = Promise.resolve();
  // A revert or clear ends the session in a reload. A save after it starts would undo
  // it, so nothing is saved until the reload, or until the revert or clear fails.
  let ending = false;
  return (store) => {
    // Redux forbids dispatching while middleware is constructed, so an engine that
    // could not open its storage announces it on the first action instead.
    let announced = !engine.unreadable;
    // The context is captured when the write is queued: a swap may retarget `current`
    // before the queue reaches this write, and it must land under the session it
    // belongs to. The queue reports a failed write and goes on. The returned write
    // still rejects, for a caller that waits on it.
    const persist = (state: S, context: Context): Promise<Error | null> => {
      const write = queue.then(async () => await engine.persist(state, context));
      queue = write.catch((e: unknown) => {
        engine.onError(new Error("failed to persist state", { cause: e }));
        store.dispatch(storeUnavailable());
      });
      return write;
    };
    const debouncedPersist = scheduler.debounce(() => {
      const context = saveContext();
      if (context != null) void persist(store.getState() as S, context);
    }, debounceInterval);
    return (next) => (action) => {
      const result = next(action);
      if (!announced) {
        announced = true;
        store.dispatch(storeUnavailable());
      }
      const type = (action as Action | undefined)?.type;
      // A failed save dispatches this, so saving on it would retry the failure forever.
      if (type === storeUnavailable.type) return result;
      const state = store.getState() as S;
      if (type === revertState.type || type === clearState.type) {
        if (ending) return result;
        ending = true;
        debouncedPersist.cancel();
        const reverting = type === revertState.type;
        const context = current;
        // Mid-swap, no partition holds what the store shows. The swap's flush already
        // selected the target, so the reload alone composes it.
        const swapping = swap != null;
        queue = queue
          .then(async () => {
            if (!reverting) await engine.clear();
            else if (!swapping) await engine.revert(context, state);
            engine.reload();
          })
          .catch((err: unknown) => {
            ending = false;
            debouncedPersist();
            engine.onError(
              new Error(`failed to ${reverting ? "revert" : "clear"} state`, {
                cause: err,
              }),
            );
          });
      } else if (type === flushState.type) {
        const context = saveContext();
        // Mid-swap, the swap's own flush is the last save before the hydrate.
        if (context == null || ending) return queue;
        debouncedPersist.cancel();
        return persist(state, context).then((refused) => {
          if (refused != null) throw refused;
        });
      } else if (type === clearVault.type) {
        const cleared = queue.then(async () => await engine.clearVault());
        // The caller gets the error.
        queue = cleared.catch(() => {});
        return cleared;
      } else if (type === purge.type) {
        const { payload } = action as PayloadAction<string>;
        queue = queue
          .then(async () => await engine.purge(payload))
          .catch((err: unknown) => {
            engine.onError(
              new Error("failed to purge stored Core state", { cause: err }),
            );
          });
      } else if (type === hydrate.type) {
        swap = null;
        current = getContext(state);
        if (!ending) debouncedPersist();
      } else {
        const ctx = getContext(state);
        if (!contextsEqual(ctx, current)) {
          const old = current;
          // A swap in flight already flushed the store's slices, and may have left the
          // Core they came from.
          const superseded = swap;
          const includeCore = ctx.core !== old.core || superseded?.includeCore === true;
          // The Core stayed, so the user picked this project during a Core swap.
          const projectPicked =
            includeCore && ctx.core === old.core && ctx.project != null;
          // Once a revert or clear starts, the store's slices must not be written back.
          const flushOld = superseded == null && !ending;
          const started = { includeCore, failed: false };
          swap = started;
          debouncedPersist.cancel();
          current = ctx;
          const gen = ++swapGen;
          store.dispatch(beginSwap());
          queue = queue
            .then(async () => {
              if (flushOld) await engine.persist(state, old);
              if (gen !== swapGen) return;
              const loaded = await engine.loadSwap(
                state,
                ctx,
                includeCore,
                projectPicked,
              );
              if (gen !== swapGen) return;
              store.dispatch(hydrate(loaded));
            })
            .catch((err: unknown) => {
              if (gen === swapGen) {
                started.failed = true;
                store.dispatch(endSwap());
              }
              engine.onError(
                new Error("failed to swap session context", { cause: err }),
              );
            });
        } else if (!ending && saveContext() != null) debouncedPersist();
      }
      return result;
    };
  };
};

const passThrough: Middleware<record.Unknown> = () => (next) => (action) =>
  next(action);

/**
 * Opens persistence over the redux store: composes the state held for the session
 * context found on disk, and builds the middleware that keeps it written. Only the main
 * window persists; every other window gets no state and a pass-through middleware.
 * @param config - The configuration for the engine.
 * @returns The composed state to preload the store with, and the middleware to install
 * on it.
 * @throws {Error} if a slice is in no scope and not declared transient.
 */
export const open = async <S extends object>(
  config: Config<S>,
): Promise<{ initialState?: S; middleware: Middleware<record.Unknown> }> => {
  validateScopes(config.initial, config.scopes);
  if (!Runtime.isMainWindow()) return { middleware: passThrough };
  const engine = await Engine.open(config);
  return {
    initialState: engine.initialState,
    middleware: createMiddleware(engine, config.getContext, config.debounceInterval),
  };
};
