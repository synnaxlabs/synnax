// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  isConnectionError,
  PathError,
  query,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import {
  useDebouncedCallback,
  useDestructors,
  useSyncedRef,
} from "@synnaxlabs/lyra/hooks";
import { compareDeps, useMemoCompare } from "@synnaxlabs/lyra/memo";
import { Status } from "@synnaxlabs/lyra/status";
import {
  caseconv,
  type CrudeTimeSpan,
  deep,
  type destructor,
  state,
  strings,
  TimeSpan,
} from "@synnaxlabs/x";
import {
  type Dispatch,
  type RefObject,
  type SetStateAction,
  use,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { z } from "zod";

import {
  errorResult,
  loadingResult,
  nullClientResult,
  type Result,
  type ResultStatus,
  successResult,
} from "@/flux/result";
import { Suspend } from "@/flux/suspend";
import type { UpdateParams } from "@/flux/update";
import { Synnax } from "@/synnax";

export interface FormUpdateParams<Schema extends z.ZodType<query.Data>>
  extends
    Omit<UpdateParams<z.infer<Schema>>, "data" | "onChange" | "onOptimisticComplete">,
    Omit<Form.UseReturn<Schema>, "setStatus"> {
  /**
   * The record as the Core stores it, as far as the form knows: the values it read,
   * then those of each save and each listener reset. Undefined until it reads or saves.
   */
  stored: z.infer<Schema> | undefined;
}

/** Client and query handles for a form operation. */
interface FormClientParams<Query extends query.Params> {
  client: Client;
  query: Query | null;
}

export interface CreateFormParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
> {
  name: string;
  schema: Schema;
  initialValues: z.infer<Schema>;
  /**
   * Fetches the record's form values. Omit for a form that never reads. The
   * hook suspends on this, so the form is built from real values rather than
   * from a placeholder the fetch overwrites.
   */
  retrieve?: (params: Suspend.RetrieveParams<Query>) => Promise<z.infer<Schema>>;
  /**
   * Projects the record's form values out of the domain client's cache.
   * A hit resolves the read synchronously, with no fetch and no suspension.
   */
  getCached?: (params: Suspend.RetrieveParams<Query>) => z.infer<Schema> | undefined;
  update: (params: FormUpdateParams<Schema>) => Promise<void>;
  /** Names the record in the status of a failed save, such as by its name field. */
  statusName?: (values: z.infer<Schema>) => string;
  /**
   * Reports whether a save of the values creates their record, so a failed save says
   * "create". Defaults to whether the form holds no stored record.
   */
  isNew?: (values: z.infer<Schema>) => boolean;
  mountListeners?: (
    params: FormMountListenersParams<Query, Schema>,
  ) => destructor.Destructor | destructor.Destructor[];
  /**
   * Canonicalizes the caller's query before anything reads it: `retrieve`,
   * `mountListeners`, and `getCached` all receive the one normalized,
   * identity-stable object. Merge defaults here instead of at each callback,
   * where a per-call spread would mint a fresh object and miss the client's
   * query memos. Must preserve fields it does not set.
   */
  normalizeQuery?: <Q extends Query>(query: Q) => Q;
}

export type UseFormReturn<Schema extends z.ZodType<query.Data>> = Omit<
  Result<z.infer<Schema>>,
  "data"
> & {
  form: Form.UseReturn<Schema>;
  save: (opts?: query.FetchOptions) => void;
  /** Like save, but resolves true once the update has been persisted. */
  saveAsync: (opts?: query.FetchOptions) => Promise<boolean>;
};

export interface FormBeforeSaveParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>
  extends Form.UseReturn<Schema>, FormClientParams<Query> {}

interface FormMountListenersParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>
  extends Form.UseReturn<Schema>, Omit<FormClientParams<Query>, "query"> {
  query: Query;
  /**
   * Drops the pending autosave, aborts one already running, and stops further ones.
   * Call when the record no longer exists: a save queued before a delete would
   * otherwise write it back. A later live reset, such as from a delete that rolls
   * back, starts a fresh draft.
   */
  abandon: () => void;
}

export interface AfterSaveParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
> extends FormBeforeSaveParams<Query, Schema> {}

export interface BeforeValidateParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
> extends FormBeforeSaveParams<Query, Schema> {}

export interface UseFormParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
> extends Pick<Form.UseParams<Schema>, "onHasTouched" | "mode"> {
  initialValues?: z.infer<Schema>;
  autoSave?: boolean;
  /**
   * How long to wait after a change before autosaving. Raise it for a form with a
   * continuous input, such as a drag handle or a color picker, where one gesture
   * emits a burst of changes. Zero saves on every change.
   */
  autoSaveDebounce?: CrudeTimeSpan;
  /** The record to edit, or null for a form with nothing to read. */
  query: Query | null;
  beforeValidate?: (params: BeforeValidateParams<Query, Schema>) => boolean | void;
  beforeSave?: (params: FormBeforeSaveParams<Query, Schema>) => Promise<boolean>;
  afterSave?: (params: AfterSaveParams<Query, Schema>) => void;
}

export interface UseForm<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
> {
  (params: UseFormParams<Query, Schema>): UseFormReturn<Schema>;
}

const DEFAULT_SET_OPTIONS: Form.SetOptions = {
  markTouched: false,
  notifyOnChange: false,
};

const DEFAULT_AUTO_SAVE_DEBOUNCE = TimeSpan.milliseconds(200);

const covers = (pending: Set<string>, path: string): boolean =>
  [...pending].some((p) => deep.pathsMatch(path, p));

const ABSENT = Symbol("absent");

/**
 * @returns the live value at the path, null and undefined included, or ABSENT when the
 * value that holds it is gone.
 */
const readLive = (live: unknown, path: string): unknown => {
  const found = deep.resolve(live, path);
  if (found != null) return found.value;
  const cut = path.lastIndexOf(deep.SEPARATOR);
  const parent = cut === -1 ? live : deep.get(live, path.slice(0, cut));
  return parent == null ? ABSENT : undefined;
};

/**
 * @returns the value to write at the path, with live values kept at pending paths. A
 * pending path into a list entry the value no longer holds is dropped, unless it also
 * reads as a path into a kept entry, as `a.b` does when the list keeps `a`.
 */
const keepPending = <V>(
  live: unknown,
  path: string,
  value: V,
  pending: Set<string>,
): V => {
  let kept = value;
  for (const p of pending) {
    if (!deep.pathsMatch(p, path)) continue;
    const current = readLive(live, p);
    if (current === ABSENT) continue;
    const at = path === "" ? p : p.slice(path.length + 1);
    if (!deep.canSet(kept, at)) continue;
    if (kept === value) kept = deep.copy(value);
    deep.set(kept, at, current);
  }
  return kept;
};

/** The values a save wrote, and the stored record its update read. */
interface Saved<V> {
  written: V;
  read: V | undefined;
}

/** Edits that lost their connection, kept until a live reset or a save takes them. */
interface Missed {
  paths: Set<string>;
  /** Whether the next live reset can save the edits again. */
  retryable: boolean;
  /** The error that the form shows for the edits. */
  result: Result<undefined>;
}

/**
 * Edits that lost their connection, to values that another writer then changed. The
 * form shows them and their error until the user edits them again, an explicit save
 * takes them, or the record holds them.
 */
type Held = Pick<Missed, "paths" | "result">;

/** The edits that a running save carries. */
interface Sending<V> {
  paths: Set<string>;
  /** The values the save writes. */
  values: V | undefined;
  /**
   * The paths at which a live reset held the sent value, and whether the last reset
   * still did. False means that another writer replaced the value after the Core
   * applied the save, or that the save rolled back.
   */
  landed: Map<string, boolean>;
}

interface SaveRequest {
  /** Set once a caller asks for the save, so a failed validation shows its error. */
  explicit: boolean;
  retry?: Missed;
  revision: number;
}

/** A save waiting on the one before it, and the signal its callers issued it under. */
interface QueuedSave {
  promise: Promise<boolean>;
  signal?: AbortSignal;
  request: SaveRequest;
}

interface PersistParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>
  extends
    Pick<UseFormParams<Query, Schema>, "beforeValidate" | "beforeSave" | "afterSave">,
    Pick<
      CreateFormParams<Query, Schema>,
      "name" | "schema" | "update" | "statusName" | "isNew"
    > {
  params: FormBeforeSaveParams<Query, Schema>;
  stored: RefObject<z.infer<Schema> | undefined>;
  setResult: Dispatch<SetStateAction<Result<undefined>>>;
  addStatus: Status.Adder;
  signal?: AbortSignal;
  explicit: boolean;
  /** Returns false once the form stops or shows another record. */
  current: () => boolean;
  /** Reads the values to write. */
  readValues: () => z.infer<Schema>;
  /** Marks the edits as sent. Returns false when the save must not write them. */
  takeEdits: () => boolean;
}

/**
 * Puts a Core refusal of one value on the field that shows it, as a sentence about the
 * field such as "Local address must be an IP address", and focuses that field.
 * @param written - the values that the refused save sent.
 * @returns false when the error names no value that a part of the form shows at its
 * own path, or when the value changed after the save sent it.
 */
const markRefusedField = <Schema extends z.ZodType<query.Data>>(
  error: unknown,
  schema: Schema,
  form: Form.UseReturn<Schema>,
  written: z.infer<Schema>,
): boolean => {
  if (!PathError.matchExact(error)) return false;
  const { path: camel } = caseconv.snakeToCamelPath(error.path, { schema });
  const path = deep.resolvePath(camel.join(deep.SEPARATOR), written);
  if (!deep.equal(deep.get(form.value(), path), deep.get(written, path))) return false;
  const target = deep.target(path);
  const field = strings.toSentence(deep.element(path, -1));
  const message = `${field} ${error.error.message}`;
  form.setStatus(target, { key: path, variant: "error", message });
  if (form.focus(target, { optional: true, exact: true })) return true;
  form.clearStatus(target);
  return false;
};

/**
 * Validates and writes the form, reporting progress through `setResult`. When
 * `explicit` and the form is invalid, the part that shows the first error takes focus,
 * or a toast shows the error. When `explicit` and the Core refuses a value that a field
 * shows, the error goes on that field and nowhere else.
 * @returns the saved values, the error of a lost connection, or undefined otherwise.
 */
const persist = async <
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>({
  name,
  schema,
  params,
  stored,
  update,
  statusName,
  isNew,
  beforeValidate,
  beforeSave,
  afterSave,
  setResult,
  addStatus,
  signal,
  explicit,
  current,
  readValues,
  takeEdits,
}: PersistParams<Query, Schema>): Promise<
  Saved<z.infer<Schema>> | Pick<Missed, "result"> | undefined
> => {
  let written: z.infer<Schema> | undefined;
  try {
    if (beforeValidate?.(params) === false) return undefined;
    if (!(await params.validateAsync())) {
      if (explicit && current()) Form.focusFirstError(params);
      return undefined;
    }
    if (!current()) return undefined;
    setResult(loadingResult(`updating ${name}`, undefined));
    if ((await beforeSave?.(params)) === false) {
      setResult(successResult(`updated ${name}`, undefined));
      return undefined;
    }
    if (signal?.aborted === true || !takeEdits()) {
      setResult(successResult(`updated ${name}`, undefined));
      return undefined;
    }
    const setStatus = (setter: state.SetArg<ResultStatus<never>>) =>
      setResult((p) => {
        const nextStatus = state.resolve(setter, p.status);
        return {
          ...p,
          status: nextStatus,
          variant: nextStatus.variant,
        } as Result<undefined>;
      });
    written = readValues();
    const read = stored.current;
    await update({ ...params, value: readValues, setStatus, stored: read });
    setResult(successResult(`updated ${name}`, undefined));
    if (current() && afterSave != null) afterSave(params);
    return { written, read };
  } catch (error) {
    if (signal?.aborted === true) return undefined;
    if (
      explicit &&
      written !== undefined &&
      current() &&
      markRefusedField(error, schema, params, written)
    ) {
      setResult(successResult(`updated ${name}`, undefined));
      return undefined;
    }
    const failed = written ?? params.value();
    const created = isNew?.(failed) ?? stored.current == null;
    const verb = created ? "create" : "update";
    const res = errorResult(
      {
        message: `Failed to ${verb} ${name}`,
        name: statusName?.(failed) ?? "",
      },
      error,
    );
    addStatus(res.status);
    setResult(res);
    return isConnectionError(error) ? { result: res } : undefined;
  }
};

interface Committed<Data> {
  /** The answer the form committed for its client and query, if it committed one. */
  answer: { data: Data } | null;
  /** Keeps the answer of the render that commits. Call it in a layout effect. */
  commit: (data: Data | undefined) => void;
}

/**
 * Keeps the answer a form committed for its client and query.
 * @returns a new object on each render, read from the last commit.
 */
const useCommitted = <Query, Data>(
  client: Client | null,
  q: Query | null,
): Committed<Data> => {
  // Render must read what the last commit wrote, which only a ref holds.
  "use no memo";
  const held = useRef<{
    client: Client | null;
    query: Query | null;
    data: Data;
  } | null>(null);
  /* eslint-disable synnax/react-compiler */
  const last = held.current;
  return {
    answer:
      last != null && last.client === client && last.query === q
        ? { data: last.data }
        : null,
    commit: (data) => {
      held.current = data === undefined ? null : { client, query: q, data };
    },
  };
  /* eslint-enable synnax/react-compiler */
};

export const createForm = <
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>({
  name,
  schema,
  retrieve,
  getCached,
  mountListeners,
  update,
  statusName,
  isNew,
  initialValues: baseInitialValues,
  normalizeQuery,
}: CreateFormParams<Query, Schema>): UseForm<Query, Schema> => {
  const locals = new WeakMap<Client, Suspend.LocalCache<z.infer<Schema>>>();
  // The last form to unmount drops the settled answer, so a later mount reads again.
  const holdSettled = (client: Client, q: Query): (() => void) => {
    const local = Suspend.localFor(locals, client);
    const hash = query.hash(q);
    const release = Suspend.subscribeReader(local, hash, () => {});
    return () => {
      release();
      if (!local.listeners.has(hash)) Suspend.invalidate(local, hash);
    };
  };
  const useForm = ({
    query,
    initialValues,
    autoSave = false,
    autoSaveDebounce = DEFAULT_AUTO_SAVE_DEBOUNCE,
    afterSave,
    beforeSave,
    beforeValidate,
    onHasTouched,
    mode,
  }: UseFormParams<Query, Schema>): UseFormReturn<Schema> => {
    const [result, setResult] = useState<Result<undefined>>(() =>
      successResult(`retrieved ${name}`, undefined),
    );
    const client = Synnax.use();
    const listeners = useDestructors();
    const addStatus = Status.useAdder();
    const memoQuery = Suspend.useMemoQuery(query, normalizeQuery);

    const committed = useCommitted<Query, z.infer<Schema>>(client, memoQuery);
    const pending = Suspend.usePendingFetch<Query>(memoQuery);
    let retrieved: z.infer<Schema> | undefined;
    if (memoQuery != null && client != null) {
      const params = { client, query: memoQuery };
      // Once the form commits an answer, its state is built and its listeners carry
      // later changes, so it reads the cache again only for another client or query.
      const kept = committed.answer;
      if (retrieve == null) retrieved = kept != null ? kept.data : getCached?.(params);
      else {
        const local = Suspend.localFor(locals, client);
        const fetchParams = { name, retrieve, getCached, local };
        // A change can land after a fetch ends and before React replays the form, so
        // the data comes from the state after each `use`, never from the fetch.
        let index = 0;
        while (true) {
          const cached = kept != null ? kept.data : getCached?.(params);
          const settled = Suspend.settledFor(params, local);
          const answered = cached !== undefined || settled != null;
          use(Suspend.signalFor(params, fetchParams, pending, index, answered));
          if (cached !== undefined) {
            retrieved = cached;
            break;
          }
          if (settled != null) {
            if ("error" in settled) throw settled.error;
            retrieved = settled.data;
            break;
          }
          index++;
        }
      }
    }

    useLayoutEffect(() => committed.commit(retrieved));

    const abandoned = useRef(false);
    const [initialAbort] = useState(() => new AbortController());
    const abortRef = useRef(initialAbort);
    // Paths edited since the running save read the form, and the paths that save
    // carries. The Core holds neither yet, so a listener or a save writing back what it
    // sent would revert them, and the next save would store the reverted value.
    const unsaved = useRef(new Set<string>());
    const revision = useRef(0);
    const sending = useRef<Sending<z.infer<Schema>> | null>(null);
    const missed = useRef<Missed | null>(null);
    const held = useRef<Held | null>(null);
    // A new edit takes the place of each lost one that it overlaps.
    const supersede = (path: string): void => {
      for (const lost of [missed, held])
        for (const p of lost.current?.paths ?? []) {
          if (!deep.pathsMatch(p, path) && !deep.pathsMatch(path, p)) continue;
          unsaved.current.add(p);
          lost.current?.paths.delete(p);
          if (lost.current?.paths.size === 0) lost.current = null;
        }
    };
    // The client cache can lag a save: it changes only on the Core's signal.
    const stored = useRef(retrieved);
    const values = retrieved ?? initialValues ?? baseInitialValues;
    const form = Form.use<Schema>({
      schema,
      values,
      onChange: ({ path }) => {
        // A reset reports an empty path. Saving on it would loop.
        if (path === "") return;
        unsaved.current.add(path);
        supersede(path);
        revision.current++;
        if (autoSave && !abandoned.current) debouncedSave(revision.current);
      },
      onHasTouched,
      mode,
    });
    const noNotifySet: Form.SetFunc = (path, value, options) =>
      form.set(path, value, { ...options, ...DEFAULT_SET_OPTIONS });
    const draftPaths = () =>
      new Set([...unsaved.current, ...(missed.current?.paths ?? [])]);
    const heldPaths = () => held.current?.paths ?? new Set<string>();
    const unsentPaths = () => new Set([...unsaved.current, ...heldPaths()]);
    const pendingPaths = () =>
      new Set([...draftPaths(), ...heldPaths(), ...(sending.current?.paths ?? [])]);
    const listenerSet: Form.SetFunc = (target, value, options) => {
      const path = String(target);
      const pending = pendingPaths();
      if (covers(pending, path)) return;
      noNotifySet(target, keepPending(form.value(), path, value, pending), options);
    };
    // The reset values become the baseline, so each pending edit stays touched.
    const resetKeeping = (pending: () => Set<string>) => (next?: z.infer<Schema>) => {
      const live = form.value();
      const kept = next == null ? new Set<string>() : pending();
      form.reset(next);
      for (const p of kept) {
        const edit = readLive(live, p);
        if (edit === ABSENT || !deep.canSet(form.value(), p)) continue;
        form.set(deep.target(p), edit, { notifyOnChange: false });
      }
    };
    // A return to the same key still starts a new visit. A retained callback
    // must not write to the new draft.
    const [restoration, setRestoration] = useState(0);
    // A form with no query reads nothing from the client, so its draft outlives it.
    const source = memoQuery == null ? null : client;
    const visit = useMemoCompare(
      () => ({ client: source, query: memoQuery, restoration }),
      compareDeps,
      [source, memoQuery, restoration],
    );
    const active = useRef(visit);
    const current = () => active.current === visit && !abandoned.current;
    const valuesRef = useSyncedRef(values);
    const retrievedRef = useSyncedRef(retrieved);
    // Holds each lost edit to a value that another writer changed, so that no save the
    // user did not ask for writes over that change.
    const holdChanged = (
      before: z.infer<Schema> | undefined,
      after: z.infer<Schema> | undefined,
    ): void => {
      const lost = missed.current;
      if (lost == null) return;
      const paths = [...lost.paths].filter(
        (path) => !deep.equal(readLive(before, path), readLive(after, path)),
      );
      if (paths.length === 0) return;
      held.current = {
        paths: new Set([...heldPaths(), ...paths]),
        result: lost.result,
      };
      paths.forEach((path) => lost.paths.delete(path));
      if (lost.paths.size === 0) missed.current = null;
    };
    // Reads the form with the stored value at each held path.
    const readUnheld = () => keepPending(stored.current, "", form.value(), heldPaths());
    const runSave = async (
      opts: query.FetchOptions,
      request: SaveRequest,
    ): Promise<boolean> => {
      const signal = opts.signal ?? abortRef.current.signal;
      if (client == null) {
        setResult(nullClientResult<undefined>(`update ${name}`));
        return false;
      }
      const retry = request.explicit ? undefined : request.retry;
      const ready = () =>
        current() &&
        (request.explicit ||
          (retry == null
            ? request.revision === revision.current
            : missed.current === retry && unsaved.current.size === 0));
      if (!ready()) return false;
      const sent = new Set<string>();
      const landed = new Map<string, boolean>();
      let before: z.infer<Schema> | undefined;
      const persisted = await persist({
        name,
        schema,
        params: {
          client,
          query: memoQuery,
          ...form,
          set: (...args) => {
            if (current()) noNotifySet(...args);
          },
          reset: (next) => {
            if (current()) resetKeeping(unsentPaths)(next);
          },
        },
        stored,
        update,
        statusName,
        isNew,
        beforeValidate,
        beforeSave,
        afterSave,
        // A save that leaves held edits behind does not clear their error.
        setResult: (next) => {
          if (!current()) return;
          const kept = held.current?.result;
          setResult((prev) => {
            const result = state.resolve(next, prev);
            return kept == null || result.variant === "error" ? result : kept;
          });
        },
        addStatus,
        signal,
        explicit: request.explicit,
        current,
        readValues: readUnheld,
        takeEdits: () => {
          // Validation and beforeSave can yield while a newer edit or reset arrives.
          if (!ready()) return false;
          revision.current++;
          for (const path of draftPaths()) sent.add(path);
          if (request.explicit) {
            for (const path of heldPaths()) sent.add(path);
            held.current = null;
          }
          before = stored.current;
          sending.current = { paths: sent, values: readUnheld(), landed };
          unsaved.current = new Set();
          missed.current = null;
          return true;
        },
      });
      const saved = persisted != null && "written" in persisted;
      if (!current()) return saved;
      sending.current = null;
      if (persisted == null) sent.forEach((path) => unsaved.current.add(path));
      else if ("result" in persisted) {
        const { result } = persisted;
        missed.current = { paths: sent, retryable: retry == null, result };
        if (held.current != null) held.current.result = result;
        [...unsaved.current].forEach(supersede);
        // Another writer can change a value during the send.
        holdChanged(before, stored.current);
      } else if (stored.current === persisted.read) stored.current = persisted.written;
      else {
        // A listener reset landed during the save. It can be older than the write, so
        // keep the written values at the paths this save sent, except where a later
        // writer already replaced them.
        for (const [path, own] of landed) if (!own) sent.delete(path);
        stored.current = keepPending(persisted.written, "", stored.current, sent);
        if ([...landed.values()].includes(false))
          resetKeeping(unsentPaths)(stored.current);
      }
      return saved;
    };

    // Saves of one record run one at a time. A caller that reads the form, awaits the
    // Core, then writes back leaves a window an autosave fires in; concurrent writes
    // reach the Core in either order, so the pre-write values can land last and undo
    // the save.
    const pendingSave = useRef<Promise<unknown>>(null);
    // A save that has not started reads the live form when it does, so it already
    // carries what a later caller would write. Later callers join it instead of
    // queueing a duplicate. Only callers under one signal join, so an abort still
    // reaches every save it was issued for.
    const queuedSave = useRef<QueuedSave>(null);
    const queueSave = async (
      opts: query.FetchOptions,
      explicit: boolean,
      retry?: Missed,
    ): Promise<boolean> => {
      const signal = opts.signal ?? abortRef.current.signal;
      if (!current()) return false;
      const queued = queuedSave.current;
      if (queued != null && queued.signal === signal) {
        if (explicit) queued.request.explicit = true;
        if (retry == null) {
          queued.request.revision = revision.current;
          queued.request.retry = undefined;
        }
        return await queued.promise;
      }
      const request = { explicit, retry, revision: revision.current };
      const promise = (pendingSave.current ?? Promise.resolve()).then(async () => {
        if (queuedSave.current?.promise === promise) queuedSave.current = null;
        // A queued save reads the live form, which now holds another record.
        return current() ? await runSave(opts, request) : false;
      });
      queuedSave.current = { promise, signal, request };
      pendingSave.current = promise.catch(() => {});
      return await promise;
    };
    const saveAsync = async (opts: query.FetchOptions = {}): Promise<boolean> =>
      await queueSave(opts, true);
    const save = (opts?: query.FetchOptions) => void saveAsync(opts);

    const autoSaveRef = useSyncedRef(
      (retry?: Missed) => void queueSave({}, false, retry),
    );
    // A save can consume a timer while it waits. A later edit has its own timer.
    const debouncedSave = useDebouncedCallback(
      (scheduled: number) => {
        if (revision.current === scheduled) autoSaveRef.current();
      },
      autoSaveDebounce,
      [],
    );
    useEffect(() => () => debouncedSave.flush(), [debouncedSave]);
    // Flush new edits on close, but retire retries waiting on an earlier save.
    useEffect(
      () => () => {
        missed.current = null;
      },
      [],
    );

    useLayoutEffect(() => {
      if (active.current === visit) return;
      const restored =
        active.current.restoration !== restoration &&
        active.current.query === memoQuery &&
        active.current.client === source;
      active.current = visit;
      debouncedSave.cancel();
      missed.current = null;
      held.current = null;
      queuedSave.current = null;
      abandoned.current = false;
      abortRef.current = new AbortController();
      unsaved.current = new Set();
      sending.current = null;
      if (!restored) stored.current = retrievedRef.current;
      form.reset(restored ? stored.current : valuesRef.current);
      setResult(successResult(`retrieved ${name}`, undefined));
    }, [visit, source, memoQuery, restoration, form, debouncedSave]);

    const listenerReset = (next?: z.infer<Schema>) => {
      if (abandoned.current) {
        if (next != null) {
          stored.current = next;
          setRestoration((n) => n + 1);
        }
        return;
      }
      if (next != null) {
        const before = stored.current;
        stored.current = next;
        const { paths = [], values: sent, landed } = sending.current ?? {};
        for (const path of paths)
          if (deep.equal(readLive(sent, path), readLive(next, path)))
            landed?.set(path, true);
          else if (landed?.has(path)) landed.set(path, false);
        const shown = held.current?.result ?? missed.current?.result;
        let saved = true;
        for (const lost of [missed, held])
          for (const path of lost.current?.paths ?? []) {
            const edit = readLive(form.value(), path);
            const matches = deep.equal(edit, readLive(next, path));
            if (!matches && edit !== ABSENT && deep.canSet(next, path)) continue;
            if (!matches) saved = false;
            lost.current?.paths.delete(path);
            if (lost.current?.paths.size === 0) lost.current = null;
          }
        holdChanged(before, next);
        // The record holds each lost edit, so the error no longer applies.
        if (shown != null && saved && missed.current == null && held.current == null)
          setResult((prev) =>
            prev === shown ? successResult(`updated ${name}`, undefined) : prev,
          );
      }
      resetKeeping(pendingPaths)(next);
      if (
        next != null &&
        autoSave &&
        missed.current?.retryable &&
        unsaved.current.size === 0
      ) {
        missed.current.retryable = false;
        autoSaveRef.current(missed.current);
      }
    };

    // Nothing keeps the settled answer current once no form shows it.
    useEffect(() => {
      if (client == null || memoQuery == null) return;
      return holdSettled(client, memoQuery);
    }, [client, memoQuery]);

    const abandon = () => {
      // The record can disappear again before React commits its restoration.
      if (abandoned.current) setRestoration(visit.restoration);
      abandoned.current = true;
      missed.current = null;
      held.current = null;
      debouncedSave.cancel();
      abortRef.current.abort();
    };

    useEffect(() => {
      if (memoQuery == null || client == null || mountListeners == null) return;
      listeners.cleanup();
      // A previous listener can fire after the next layout but before cleanup.
      let attached = true;
      const watching = () => attached && active.current === visit;
      listeners.set(
        mountListeners({
          client,
          query: memoQuery,
          ...form,
          set: (...args) => {
            if (attached && current()) listenerSet(...args);
          },
          reset: (next) => {
            if (watching()) listenerReset(next);
          },
          abandon: () => {
            if (watching()) abandon();
          },
        }),
      );
      return () => {
        attached = false;
        listeners.cleanup();
      };
    }, [client, memoQuery, visit, form, listenerSet, listenerReset, abandon]);

    return { form, save, saveAsync, ...result };
  };
  return useForm;
};
