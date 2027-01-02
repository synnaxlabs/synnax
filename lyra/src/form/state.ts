// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  deep,
  type destructor,
  errors,
  map,
  observe,
  strings,
  zod,
} from "@synnaxlabs/x";
import type { z } from "zod";
import { $ZodAsyncError } from "zod/v4/core";

import type { Entry, Store } from "@/form/store";
import { Status } from "@/status";

/**
 * @returns parse params that word each issue whose schema gives no message as a
 * sentence about its field. prefix is the path in the form of the value parsed.
 */
const wordIssues = (prefix: PropertyKey[] = []) => ({
  error: (issue: z.core.$ZodRawIssue) =>
    strings.capitalize(
      zod.issueMessage({ ...issue, path: [...prefix, ...(issue.path ?? [])] }),
    ),
});

const PARSE_PARAMS = wordIssues();

export interface FieldState<V = unknown> {
  value: V;
  status: Status.Status;
  touched: boolean;
  /** Whether the schema refuses the field emptied: "" for text, [] for a list. */
  required: boolean;
  /**
   * The text as the user typed it, while it has whitespace at its ends that the value
   * does not. Only a field whose schema `zod.trimmed` marks has one.
   */
  draft?: string;
}

// The object or array that holds the value at the path, or would hold it. A part the
// values lack counts as one part.
const parentOf = (values: unknown, path: string): unknown => {
  const found = deep.resolve(values, path);
  if (found != null) return found.parent;
  const cut = path.lastIndexOf(deep.SEPARATOR);
  return cut === -1 ? values : deep.get(values, path.slice(0, cut));
};

// The path of the object or array that holds the value at the path, or null when
// nothing holds the path. A keyed entry's key can hold the separator, so the parts come
// from the values.
const parentPath = (values: unknown, path: string): string | null => {
  const found = deep.resolve(values, path);
  if (found == null) return null;
  let cut = path.lastIndexOf(deep.SEPARATOR);
  while (cut > 0) {
    const prefix = path.slice(0, cut);
    if (deep.get(values, prefix) === found.parent) return prefix;
    cut = path.lastIndexOf(deep.SEPARATOR, cut - 1);
  }
  return "";
};

// The value a cleared input leaves for a field of this value's type, or undefined when
// no input can clear it.
const emptyValue = (value: unknown): unknown =>
  typeof value === "string" ? "" : Array.isArray(value) ? [] : undefined;

// An asynchronous check cannot run while a field renders, so a schema with one never
// marks its field.
const refusesEmpty = (schema: z.ZodType, value: unknown): boolean => {
  const empty = emptyValue(value);
  if (empty === undefined) return false;
  try {
    return !schema.safeParse(empty).success;
  } catch (e) {
    if (e instanceof $ZodAsyncError) return false;
    throw errors.fromUnknown(e);
  }
};

export interface RequiredGetOptions {
  optional?: false;
}

export interface GetOptions {
  /** Whether a path the form cannot serve returns null instead of throwing. */
  optional?: boolean;
}

const getVariant = (issue: z.core.$ZodIssue): Status.Variant => {
  if (issue.code === "custom" && issue.params != null && "variant" in issue.params)
    return issue.params.variant;
  return "error";
};

interface SetValueOptions {
  markTouched?: boolean;
  typing?: boolean;
}

interface Check {
  path: string;
  schema: z.ZodType;
}

export class State<Z extends z.ZodType> implements observe.Observable<void> {
  private readonly observer = new observe.Observer<void>();
  private readonly schema?: Z;
  private store: Store<z.infer<Z>>;
  initialValues: z.infer<Z>;

  private readonly statuses: Map<string, Status.Status>;
  /** Paths whose status came from `setStatus`, which validation never removes. */
  private readonly external: Set<string>;
  private readonly touched: Set<string>;
  /** The text of each field whose value the form trimmed, until the user leaves it. */
  private readonly drafts: Map<string, string>;
  private readonly checks: Set<Check>;
  private readonly cachedRefs: Map<string, { state: FieldState; stale: boolean }>;
  /** The values that the cached field states were read from. */
  private observed: z.infer<Z>;
  /** How many writes are open, so the state skips the changes it makes itself. */
  private depth = 0;
  private wholeValid = true;

  constructor(store: Store<z.infer<Z>>, schema?: Z) {
    this.schema = schema;
    this.store = store;
    this.observed = store.get();
    this.statuses = new Map();
    this.external = new Set();
    this.touched = new Set();
    this.drafts = new Map();
    this.checks = new Set();
    this.cachedRefs = new Map();
    this.initialValues = deep.copy(this.observed);
  }

  onChange(handler: observe.Handler<void>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  /** Calls every handler bound with onChange. */
  notify(): void {
    this.observer.notify();
  }

  /**
   * Reads and writes another store from now on, taking its values as the initial ones
   * and clearing statuses, touched paths, and cached field states.
   *
   * @returns whether the store changed.
   */
  setStore(store: Store<z.infer<Z>>): boolean {
    if (store === this.store) return false;
    this.store = store;
    this.observed = store.get();
    this.initialValues = deep.copy(this.observed);
    this.statuses.clear();
    this.external.clear();
    this.touched.clear();
    this.drafts.clear();
    this.cachedRefs.clear();
    // No field is touched, so only the checks have issues to show.
    this.processValidation(false, undefined);
    return true;
  }

  /** The current values. A write gives each object on its path a new identity. */
  get values(): z.infer<Z> {
    return this.store.get();
  }

  setValue(path: string, value: unknown, options?: SetValueOptions) {
    value = this.trim(path, value, options?.typing);
    this.write(() => {
      if (path === "") this.store.set("", deep.copy(value));
      else {
        this.materialize(path);
        this.store.set(path, value);
      }
    });
    this.checkTouched(path, value, options);
  }

  private fieldSchema(path: string): z.ZodType | null {
    if (this.schema == null) return null;
    return zod.getFieldSchema(this.schema, path, {
      optional: true,
      values: this.values,
    });
  }

  /**
   * @returns the value to save at the path. Text for a field that `zod.trimmed` marks
   * loses the whitespace at its ends. While the user types, the field keeps the text as
   * its draft.
   */
  private trim(path: string, value: unknown, typing = false): unknown {
    this.clearDraft(path);
    if (typeof value !== "string") return value;
    const saved = strings.trimSpace(value);
    if (saved === value) return value;
    const schema = this.fieldSchema(path);
    if (schema == null || !zod.isTrimmed(schema)) return value;
    if (typing) {
      this.drafts.set(path, value);
      this.markStale(path);
    }
    return saved;
  }

  /** @returns the draft of the path, unless its value changed since. */
  private draftOf(path: string, value: unknown): string | undefined {
    const draft = this.drafts.get(path);
    if (draft == null || strings.trimSpace(draft) === value) return draft;
    this.drafts.delete(path);
    return undefined;
  }

  /** Makes the field show its value in place of its draft. */
  clearDraft(path: string) {
    if (this.drafts.delete(path)) this.markStale(path);
  }

  /**
   * Inserts an entry into the keyed list at the path, after the entry with the key
   * `after`, or first when `after` is absent.
   */
  insert<E extends Entry>(path: string, value: E, after?: string) {
    const entryPath = `${path}.${value.key}`;
    this.write(() => {
      this.materialize(entryPath);
      this.store.insert(path, value, after);
    });
    this.checkTouched(path, deep.get(this.values, path));
  }

  /** Moves the entry with the key after the entry with the key `after`, as insert. */
  move(path: string, key: string, after?: string) {
    this.write(() => this.store.move(path, key, after));
    this.checkTouched(path, deep.get(this.values, path));
  }

  /** Runs the writes that the function makes as one change to the store. */
  batch(fn: () => void) {
    this.write(() => this.store.batch(fn));
  }

  /**
   * Follows changes that others make to the store. Each one marks stale the fields it
   * reaches and calls the callback.
   *
   * @returns a destructor that stops following.
   */
  listen(onChange: () => void): destructor.Destructor {
    const handleChange = () => {
      if (this.depth === 0 && this.refresh()) onChange();
    };
    handleChange();
    return this.store.onChange(handleChange);
  }

  // A batch refreshes once at its end, so a read or a status inside one catches up
  // first.
  private catchUp() {
    if (this.depth > 0) this.refresh();
  }

  private write(change: () => void) {
    this.depth++;
    try {
      change();
    } finally {
      this.depth--;
      if (this.depth === 0) this.refresh();
    }
  }

  /**
   * Marks stale each field whose parent changed identity since the last refresh. A
   * changed parent holds a changed field or sibling, and a sibling can be the
   * discriminator that decides the field's schema. Clears each status from `setStatus`
   * whose value changed, whoever changed it.
   *
   * @returns whether the values changed.
   */
  private refresh(): boolean {
    const prev = this.observed;
    const next = this.store.get();
    if (prev === next) return false;
    this.observed = next;
    this.clearChangedExternal(prev, next);
    this.cachedRefs.forEach((cached, path) => {
      if (parentOf(prev, path) !== parentOf(next, path)) cached.stale = true;
    });
    return true;
  }

  /** Clears each external status whose value differs between prev and next. */
  private clearChangedExternal(prev: z.infer<Z>, next: z.infer<Z>) {
    this.external.forEach((path) => {
      const before = deep.get(prev, path);
      const after = deep.get(next, path);
      if (before === after || deep.equal(before, after)) return;
      this.deleteStatus(path);
    });
  }

  /** @returns the value the schema supplies for an absent path, or undefined. */
  private schemaDefault(path: string): unknown {
    const schema = this.fieldSchema(path);
    if (schema == null) return undefined;
    const parsed = schema.safeParse(undefined);
    if (parsed.success && parsed.data != null) return parsed.data;
    // An optional object counts as defaulted when its own fields can complete it.
    const inner = zod.unwrap(schema);
    if (inner._zod.def.type !== "object") return undefined;
    const built = (inner as z.ZodObject).safeParse({});
    return built.success ? built.data : undefined;
  }

  /** @returns the first absent ancestor of the path together with its default. */
  private absentAncestor(path: string): [prefix: string, value: unknown] | null {
    const parts = path.split(".");
    for (let i = 1; i < parts.length; i++) {
      const prefix = parts.slice(0, i).join(".");
      if (deep.get(this.values, prefix) != null) continue;
      const value = this.schemaDefault(prefix);
      return value == null ? null : [prefix, value];
    }
    return null;
  }

  /**
   * Builds the absent ancestor of the path from its schema default, so a write to a
   * leaf never leaves a parent the schema would reject.
   */
  private materialize(path: string) {
    const ancestor = this.absentAncestor(path);
    if (ancestor != null) this.store.set(...ancestor);
  }

  /** Reads an absent path out of the default a write would materialize. */
  private readAbsent(path: string): unknown {
    const ancestor = this.absentAncestor(path);
    if (ancestor == null) return undefined;
    const [prefix, value] = ancestor;
    const rest = path.slice(prefix.length + 1);
    return deep.get(value, rest) ?? undefined;
  }

  private checkTouched(path: string, value: unknown, options: SetValueOptions = {}) {
    const { markTouched = true } = options;
    if (deep.equal(deep.get(this.initialValues, path), value)) this.clearTouched(path);
    else if (markTouched) this.setTouched(path);
    this.clearRestored(path);
  }

  /** Clears each touched path above or below the path that holds its initial value. */
  private clearRestored(path: string) {
    this.touched.forEach((touched) => {
      if (touched === path) return;
      if (!deep.pathsMatch(touched, path) && !deep.pathsMatch(path, touched)) return;
      const initial = deep.get(this.initialValues, touched);
      if (deep.equal(initial, deep.get(this.values, touched)))
        this.clearTouched(touched);
    });
  }

  /**
   * Sets the status of the path, keyed by the path. Validation never removes it. It
   * clears when the value at the path changes, when validation sets a status there, or
   * through `clearStatus`.
   */
  setStatus(path: string, status: Status.Crude) {
    this.catchUp();
    this.statuses.set(path, Status.create({ ...status, key: path }));
    this.external.add(path);
    this.markStale(path);
  }

  /** Clears the status of the path, the root included, or of every path when absent. */
  clearStatus(path?: string) {
    if (path != null) return this.deleteStatus(path);
    this.statuses.clear();
    this.external.clear();
    this.markStale("");
  }

  /** Deletes the status of the path alone, even when the path is the root. */
  private deleteStatus(path: string) {
    this.statuses.delete(path);
    this.external.delete(path);
    this.markStale(path);
  }

  reset(initialValues?: z.infer<Z>) {
    if (initialValues != null) this.initialValues = deep.copy(initialValues);
    this.statuses.clear();
    this.external.clear();
    this.touched.clear();
    this.drafts.clear();
    this.cachedRefs.clear();
    if (!deep.equal(this.values, this.initialValues)) {
      const nextValues = deep.copy(this.initialValues);
      this.write(() => this.store.set("", nextValues));
    }
    // No field is touched, so only the checks have issues to show.
    this.processValidation(false, undefined);
  }

  /** @returns a function that removes the check. */
  addCheck(path: string, schema: z.ZodType): destructor.Destructor {
    const check: Check = { path, schema };
    this.checks.add(check);
    return () => {
      this.checks.delete(check);
    };
  }

  setCurrentStateAsInitialValues() {
    this.initialValues = deep.copy(this.values);
    this.touched.clear();
    this.cachedRefs.clear();
  }

  setTouched(path: string) {
    this.touched.add(path);
    this.markStale(path);
  }

  clearTouched(path: string = "") {
    if (path === "") this.touched.clear();
    else this.touched.delete(path);
    this.markStale(path);
  }

  remove(path: string) {
    const parent = parentPath(this.values, path);
    this.write(() => this.store.remove(path));
    this.statuses.delete(path);
    this.clearTouched(path);
    this.cachedRefs.delete(path);
    const list = parent == null ? undefined : deep.get(this.values, parent);
    if (parent != null && Array.isArray(list)) this.checkTouched(parent, list);
    else this.clearRestored(path);
  }

  validate(validateUntouched?: boolean, path?: string): boolean {
    const result = this.schema?.safeParse(this.values, PARSE_PARAMS);
    return this.processValidation(validateUntouched, result, path);
  }

  async validateAsync(validateUntouched?: boolean, path?: string): Promise<boolean> {
    const result = await this.schema?.safeParseAsync(this.values, PARSE_PARAMS);
    return this.processValidation(validateUntouched, result, path);
  }

  private errorsToStatuses(
    issues: z.core.$ZodIssue[],
    path: PropertyKey[],
    accumulated: Status.Crude[],
  ): Status.Crude[] {
    issues.forEach((issue) => {
      const issuePath = [...path, ...issue.path];
      const resolvedPath = deep.resolvePath(issuePath.join("."), this.values);
      accumulated.push({
        key: resolvedPath,
        variant: getVariant(issue),
        message: issue.message,
      });
      if (
        issue.code === "invalid_union" &&
        issue.errors != null &&
        issue.errors.length > 0
      ) {
        // For a union, show the branch with the fewest issues on paths in the value. A
        // branch with no such issue does not count.
        const rankedIssues = issue.errors.map((subIssues) =>
          subIssues.filter((e) =>
            deep.has(this.values, [...issuePath, ...e.path].join(".")),
          ),
        );
        rankedIssues.sort((a, b) => a.length - b.length);
        const candidateError = rankedIssues.find((i) => i.length > 0);
        if (candidateError == null) return;
        this.errorsToStatuses(candidateError, issuePath, accumulated);
      }
    });
    return accumulated;
  }

  private processValidation(
    validateUntouched: boolean = false,
    result: z.ZodSafeParseResult<z.infer<Z>> | undefined,
    validationPath?: string,
  ): boolean {
    const next = new Map<string, Status.Crude>();
    // A later issue on a path replaces an earlier one, but never an error with less.
    const add = (path: string, { variant, message }: Status.Crude) => {
      if (next.get(path)?.variant === "error" && variant !== "error") return;
      next.set(path, { key: path, variant, message });
    };
    // A status outside the validated path stays while its issue remains.
    const outside = new Set<string>();
    let success = true;
    this.wholeValid = true;
    if (result?.success === false)
      this.errorsToStatuses(result.error.issues, [], []).forEach((status) => {
        const { key: issuePath, variant } = status;
        if (variant !== "warning") this.wholeValid = false;
        if (issuePath == null) return;
        const matchesPath =
          validationPath == null ||
          deep.pathsMatch(issuePath, validationPath) ||
          deep.pathsMatch(validationPath, issuePath);
        const isTouched = validateUntouched || this.touched.has(issuePath);
        if (!matchesPath) {
          outside.add(issuePath);
          return;
        }
        if (!isTouched) return;
        if (variant !== "warning") success = false;
        add(issuePath, status);
      });
    this.checks.forEach(({ path, schema }) => {
      const root = path === "";
      const value = root ? this.values : deep.get(this.values, path);
      const prefix = root ? [] : path.split(deep.SEPARATOR);
      const checked = schema.safeParse(value, wordIssues(prefix));
      if (checked.success) return;
      this.errorsToStatuses(checked.error.issues, prefix, []).forEach((status) => {
        if (status.key != null) add(status.key, status);
      });
    });
    this.statuses.forEach((status, path) => {
      if (
        status.variant === "success" ||
        this.external.has(path) ||
        next.has(path) ||
        outside.has(path)
      )
        return;
      this.deleteStatus(path);
    });
    // A status that did not change keeps its object, so its field does not re-render.
    next.forEach((status, path) => {
      this.external.delete(path);
      const prev = this.statuses.get(path);
      if (prev?.variant === status.variant && prev.message === status.message) return;
      this.statuses.set(path, Status.create(status));
      this.markStale(path);
    });
    return success;
  }

  /**
   * Whether the last validation found no error on any path, touched or not. A warning
   * does not count as an error.
   */
  get valid(): boolean {
    return this.wholeValid;
  }

  get hasBeenTouched() {
    return this.touched.size > 0;
  }

  getStatuses(): Status.Status[] {
    this.catchUp();
    return Array.from(this.statuses.values()).filter(
      (status) => status.variant !== "success",
    );
  }

  getState<V>(path: string, opts?: RequiredGetOptions): FieldState<V>;
  getState<V>(path: string, opts?: GetOptions): FieldState<V> | null;

  /**
   * Reads the state at a path. An absent value takes the schema's verdict: a default
   * is shown without being written, an optional field reads as `undefined`, and a
   * required one throws.
   *
   * @throws {Error} if the path holds no value, the schema does not supply one, and
   * `optional` is not set.
   */
  getState<V>(path: string, opts: GetOptions = {}): FieldState<V> | null {
    const { optional = false } = opts;
    this.catchUp();
    const cached = this.cachedRefs.get(path);
    if (cached != null && !cached.stale) return cached.state as FieldState<V>;
    let value = deep.get<V, z.infer<Z>>(this.values, path);
    value ??= this.readAbsent(path) as V | null;
    let required = false;
    const fieldSchema = this.fieldSchema(path);
    if (fieldSchema != null) {
      if (value == null) {
        const verdict = fieldSchema.safeParse(undefined);
        if (!verdict.success) {
          if (optional) return null;
          throw new Error(`Field ${path} is required and holds no value`);
        }
        value = verdict.data as V;
      }
      required = refusesEmpty(fieldSchema, value);
    } else if (value == null) {
      if (optional) return null;
      throw new Error(`Field ${path} is not in the form`);
    }
    const status = map.getOrInsert(this.statuses, path, () =>
      Status.create({ key: path, variant: "success", message: "" }),
    );
    const touched = this.touched.has(path);
    const draft = this.draftOf(path, value);
    // A field whose state did not change keeps its object, so it does not re-render.
    if (
      cached != null &&
      cached.state.value === value &&
      cached.state.required === required &&
      cached.state.status === status &&
      cached.state.touched === touched &&
      cached.state.draft === draft
    ) {
      cached.stale = false;
      return cached.state as FieldState<V>;
    }
    const state: FieldState<V> = { value, required, status, touched };
    if (draft != null) state.draft = draft;
    this.cachedRefs.set(path, { state, stale: false });
    return state;
  }

  /**
   * Marks stale the cached state of the path, whose status or touched flag changed, or
   * of every path when it is empty. Value changes go through refresh.
   */
  private markStale(path: string) {
    if (path === "") this.cachedRefs.forEach((cached) => (cached.stale = true));
    else {
      const cached = this.cachedRefs.get(path);
      if (cached != null) cached.stale = true;
    }
  }
}
