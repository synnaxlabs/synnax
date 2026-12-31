// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { PathError, query, type Synnax as Client } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import {
  useDebouncedCallback,
  useDestructors,
  useSyncedRef,
} from "@synnaxlabs/lyra/hooks";
import { Status } from "@synnaxlabs/lyra/status";
import {
  caseconv,
  type CrudeTimeSpan,
  deep,
  type destructor,
  state,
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
import { flushSync } from "react-dom";
import type { z } from "zod";

import { refusalText } from "@/flux/errors";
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
  /**
   * Builds the text that a field shows for a value that the Core refused. Return null
   * for the default, a sentence that names the field.
   */
  refusalText?: (path: string, message: string) => string | null;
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
   * otherwise write it back.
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

/** A save waiting on the one before it, and the signal its callers issued it under. */
interface QueuedSave {
  promise: Promise<boolean>;
  signal?: AbortSignal;
  /** Set once a caller asks for the save, so a failed validation shows its error. */
  request: { explicit: boolean };
}

/** The error at the path of a value that the Core refused. */
interface Refusal {
  path: string;
  message: string;
}

const setRefusal = <Schema extends z.ZodType<query.Data>>(
  form: Form.UseReturn<Schema>,
  { path, message }: Refusal,
): void => form.setStatus(deep.target(path), { key: path, variant: "error", message });

interface PersistParams<
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>
  extends
    Pick<UseFormParams<Query, Schema>, "beforeValidate" | "beforeSave" | "afterSave">,
    Pick<
      CreateFormParams<Query, Schema>,
      "name" | "schema" | "update" | "statusName" | "isNew" | "refusalText"
    > {
  params: FormBeforeSaveParams<Query, Schema>;
  stored: RefObject<z.infer<Schema> | undefined>;
  /** The refusals that fields showed since the last save that passed, by path. */
  refusals: RefObject<Map<string, Refusal>>;
  setResult: Dispatch<SetStateAction<Result<undefined>>>;
  addStatus: Status.Adder;
  signal?: AbortSignal;
  explicit: boolean;
  /** Returns false once the form shows another record than the one the save writes. */
  current: () => boolean;
}

/**
 * Takes the place of the record in its request off the front of an error path. A create
 * of one record sends a list of one, so its error path starts with "0" or with the name
 * of the list, as "labels.0.name" does. A batch adds "requests.0" ahead of that.
 * @param written - the values that the refused save sent. A list that they hold is a
 * value of the record, so its name stays.
 */
const ownPath = <Schema extends z.ZodType<query.Data>>(
  path: string[],
  schema: Schema,
  written: z.infer<Schema>,
): string[] => {
  if (path.length > 1 && path[0] === "0") return path.slice(1);
  let own = path;
  while (own.length > 2 && own[1] === "0") {
    const [list] = caseconv.snakeToCamelPath(own.slice(0, 1), { schema }).path;
    if (deep.resolve(written, list) != null) break;
    own = own.slice(2);
  }
  return own;
};

/**
 * Puts a Core refusal of one value on the field that shows it, as a sentence about the
 * field such as "Local address must be an IP address", and focuses that field.
 * @param written - the values that the refused save sent.
 * @returns the refusal, or null when the error names no value that a part of the form
 * shows at its own path, or when the value changed after the save sent it.
 */
const markRefusedField = <Schema extends z.ZodType<query.Data>>(
  error: unknown,
  schema: Schema,
  form: Form.UseReturn<Schema>,
  written: z.infer<Schema>,
  textOf: CreateFormParams<query.Params, Schema>["refusalText"],
): Refusal | null => {
  if (!PathError.matchExact(error)) return null;
  const own = ownPath(error.path, schema, written);
  const { path: camel } = caseconv.snakeToCamelPath(own, { schema });
  const path = deep.resolvePath(camel.join(deep.SEPARATOR), written);
  if (!deep.equal(deep.get(form.value(), path), deep.get(written, path))) return null;
  const target = deep.target(path);
  const reason = error.error.message;
  const message = textOf?.(path, reason) ?? refusalText(deep.element(path, -1), reason);
  const refusal = { path, message };
  // A closed section opens on the error, and only then shows the field to focus.
  flushSync(() => setRefusal(form, refusal));
  if (form.focus(target, { optional: true, exact: true })) return refusal;
  form.clearStatus(target);
  return null;
};

/**
 * Validates and writes the form, reporting progress through `setResult`. When
 * `explicit` and the form is invalid, the part that shows the first error takes focus,
 * or a toast shows the error. When `explicit` and the Core refuses a value that a field
 * shows, the error goes on that field and nowhere else.
 * @returns what the update wrote and read, or undefined when it wrote nothing.
 */
const persist = async <
  Query extends query.Params,
  Schema extends z.ZodType<query.Data>,
>({
  name,
  schema,
  params,
  stored,
  refusals,
  update,
  statusName,
  isNew,
  refusalText: textOf,
  beforeValidate,
  beforeSave,
  afterSave,
  setResult,
  addStatus,
  signal,
  explicit,
  current,
}: PersistParams<Query, Schema>): Promise<Saved<z.infer<Schema>> | undefined> => {
  let written: z.infer<Schema> | undefined;
  try {
    if (beforeValidate?.(params) === false) return undefined;
    if (!(await params.validateAsync())) {
      if (explicit) Form.focusFirstError(params);
      return undefined;
    }
    setResult(loadingResult(`updating ${name}`, undefined));
    if ((await beforeSave?.(params)) === false) {
      setResult(successResult(`updated ${name}`, undefined));
      return undefined;
    }
    // The form can re-point at another record during validation or `beforeSave`.
    if (signal?.aborted === true || !current()) {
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
    written = params.value();
    const read = stored.current;
    await update({ ...params, setStatus, stored: read });
    setResult(successResult(`updated ${name}`, undefined));
    if (afterSave != null) afterSave(params);
    return { written, read };
  } catch (error) {
    if (signal?.aborted === true) return undefined;
    const refused =
      explicit && written !== undefined && current()
        ? markRefusedField(error, schema, params, written, textOf)
        : null;
    if (refused != null) {
      refusals.current.set(refused.path, refused);
      setResult(successResult(`updated ${name}`, undefined));
      return undefined;
    }
    const created = isNew?.(params.value()) ?? stored.current == null;
    const verb = created ? "create" : "update";
    const res = errorResult(
      {
        message: `Failed to ${verb} ${name}`,
        name: statusName?.(params.value()) ?? "",
      },
      error,
    );
    addStatus(res.status);
    setResult(res);
    return undefined;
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
  refusalText: textOf,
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

    const abandonedRef = useRef(false);
    const [initialAbort] = useState(() => new AbortController());
    const abortRef = useRef(initialAbort);
    // Paths edited since the running save read the form, and the paths that save
    // carries. The Core holds neither yet, so a listener or a save writing back what it
    // sent would revert them, and the next save would store the reverted value.
    const unsaved = useRef(new Set<string>());
    const sending = useRef(new Set<string>());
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
        if (autoSave && !abandonedRef.current) debouncedSave();
      },
      onHasTouched,
      mode,
    });
    const noNotifySet: Form.SetFunc = (path, value, options) =>
      form.set(path, value, { ...options, ...DEFAULT_SET_OPTIONS });
    const pendingPaths = () => new Set([...unsaved.current, ...sending.current]);
    const listenerSet: Form.SetFunc = (target, value, options) => {
      const path = String(target);
      const pending = pendingPaths();
      if (covers(pending, path)) return;
      noNotifySet(target, keepPending(form.value(), path, value, pending), options);
    };
    const refusals = useRef(new Map<string, Refusal>());
    // A new value, or a status over it, takes a refusal off its field.
    const shownRefusals = (): Refusal[] => {
      const statuses = form.getStatuses();
      return [...refusals.current.values()].filter(({ path, message }) =>
        statuses.some((s) => s.key === path && s.message === message),
      );
    };
    // The Core can take a value that it refused before, such as once a channel exists.
    const dropRefusals = () => {
      for (const { path } of shownRefusals()) form.clearStatus(deep.target(path));
      refusals.current.clear();
    };
    // The reset values become the baseline, so each pending edit stays touched. A value
    // that the reset leaves in place keeps its refusal.
    const resetKeeping = (pending: () => Set<string>) => (next?: z.infer<Schema>) => {
      const live = form.value();
      const kept = next == null ? new Set<string>() : pending();
      const refused = next == null ? [] : shownRefusals();
      form.reset(next);
      // One batch, so an error that validation finds takes the place of a refusal.
      form.batch(() => {
        for (const p of kept) {
          const edit = readLive(live, p);
          if (edit === ABSENT || !deep.canSet(form.value(), p)) continue;
          form.set(deep.target(p), edit, { notifyOnChange: false });
        }
        for (const refusal of refused) {
          const { path } = refusal;
          const value = readLive(live, path);
          // The Core took an edit that its own record now holds.
          if (covers(kept, path) && deep.equal(value, readLive(next, path))) continue;
          if (deep.equal(value, readLive(form.value(), path)))
            setRefusal(form, refusal);
        }
      });
    };
    const listenerReset = (next?: z.infer<Schema>) => {
      if (next != null) stored.current = next;
      resetKeeping(pendingPaths)(next);
    };

    // Form state is built once, so a client or query pointing at a different record
    // has to replace it. Each replacement holds a new object.
    const shown = useRef({ client, query: memoQuery });
    const valuesRef = useSyncedRef(values);
    const retrievedRef = useSyncedRef(retrieved);
    useLayoutEffect(() => {
      if (shown.current.client === client && shown.current.query === memoQuery) return;
      shown.current = { client, query: memoQuery };
      abandonedRef.current = false;
      abortRef.current = new AbortController();
      unsaved.current = new Set();
      sending.current = new Set();
      stored.current = retrievedRef.current;
      form.reset(valuesRef.current);
    }, [client, memoQuery, form]);

    const runSave = async (
      opts: query.FetchOptions,
      explicit: boolean,
    ): Promise<boolean> => {
      const signal = opts.signal ?? abortRef.current.signal;
      if (client == null) {
        setResult(nullClientResult<undefined>(`update ${name}`));
        return false;
      }
      const issuedFor = shown.current;
      const current = () => shown.current === issuedFor;
      const reset = resetKeeping(() => unsaved.current);
      const sent = unsaved.current;
      sending.current = sent;
      unsaved.current = new Set();
      const persisted = await persist({
        name,
        schema,
        params: {
          client,
          query: memoQuery,
          ...form,
          // Once the form re-points, it holds another record.
          set: (target, value, options) => {
            if (current()) noNotifySet(target, value, options);
          },
          reset: (next) => {
            if (current()) reset(next);
          },
        },
        stored,
        refusals,
        update,
        statusName,
        isNew,
        refusalText: textOf,
        beforeValidate,
        beforeSave,
        afterSave,
        setResult,
        addStatus,
        signal,
        explicit,
        current,
      });
      const saved = persisted != null;
      // The form re-pointed at another record while this save ran.
      if (!current()) return saved;
      if (saved) dropRefusals();
      if (!saved) {
        for (const path of sent) unsaved.current.add(path);
      } else if (stored.current === persisted.read) stored.current = persisted.written;
      // A listener reset landed during the save. It can be older than the write, so
      // keep the written values at the paths this save sent.
      else stored.current = keepPending(persisted.written, "", stored.current, sent);
      sending.current = new Set();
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
    ): Promise<boolean> => {
      const signal = opts.signal ?? abortRef.current.signal;
      const queued = queuedSave.current;
      if (queued != null && queued.signal === signal) {
        if (explicit) queued.request.explicit = true;
        return await queued.promise;
      }
      const request = { explicit };
      const promise = (pendingSave.current ?? Promise.resolve()).then(async () => {
        if (queuedSave.current?.promise === promise) queuedSave.current = null;
        // A queued save reads the live form, which now holds another record.
        const { current } = shown;
        return current.client === client && current.query === memoQuery
          ? await runSave(opts, request.explicit)
          : false;
      });
      queuedSave.current = { promise, signal, request };
      pendingSave.current = promise.catch(() => {});
      return await promise;
    };
    const saveAsync = async (opts: query.FetchOptions = {}): Promise<boolean> =>
      await queueSave(opts, true);
    const save = (opts?: query.FetchOptions) => void saveAsync(opts);

    const autoSaveRef = useSyncedRef(() => void queueSave({}, false));
    // An explicit save that ran before the timer fired already sent every edit.
    const debouncedSave = useDebouncedCallback(
      () => {
        if (unsaved.current.size > 0) autoSaveRef.current();
      },
      autoSaveDebounce,
      [],
    );
    useEffect(() => () => debouncedSave.flush(), [debouncedSave]);

    // Nothing keeps the settled answer current once no form shows it.
    useEffect(() => {
      if (client == null || memoQuery == null) return;
      return holdSettled(client, memoQuery);
    }, [client, memoQuery]);

    const abandon = () => {
      abandonedRef.current = true;
      debouncedSave.cancel();
      abortRef.current.abort();
    };

    useEffect(() => {
      if (memoQuery == null || client == null || mountListeners == null) return;
      listeners.cleanup();
      listeners.set(
        mountListeners({
          client,
          query: memoQuery,
          ...form,
          set: listenerSet,
          reset: listenerReset,
          abandon,
        }),
      );
      return () => listeners.cleanup();
    }, [client, memoQuery, form, listenerSet, listenerReset, abandon]);

    return { form, save, saveAsync, ...result };
  };
  return useForm;
};
