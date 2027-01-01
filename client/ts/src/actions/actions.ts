// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { caseconv, deep, narrow, patch, record, zod } from "@synnaxlabs/x";
import { current, type Draft, isDraft, produce } from "immer";
import * as z from "zod";

/**
 * Result returned by a single per-variant action handler. `inverse` is the
 * action sequence the undo stack should replay to revert the handler's effect.
 * `targets` is the set of document keys the handler touched, used by consumers
 * to invalidate undoables targeting overlapping resources when a remote
 * session emits a competing action. `touches` names targets that the action
 * invalidates for other undoables, but that do not invalidate its own undoable.
 */
export interface HandlerResult<A> {
  inverse: A[];
  targets: readonly string[];
  touches?: readonly string[];
}

/**
 * NO_OP_RESULT is the zero-value HandlerResult. Return it from a handler that
 * declined to mutate state (e.g. lookup miss) so it neither contributes to the
 * undo stack nor invalidates undoables targeting the same resource.
 */
export const NO_OP_RESULT: HandlerResult<never> = { inverse: [], targets: [] };

/**
 * Result returned by a reduceAll application: the new state, the inverse
 * sequence that reverts the whole batch, and the unions of all targets and touches.
 */
export interface ReduceAllResult<S, A> {
  next: S;
  inverse: A[];
  targets: readonly string[];
  touches: readonly string[];
}

/** Converts an action into the form that the Core stores, against a doc. */
export type Encode<S, A> = (state: S, action: A) => A;

/** Applies a batch of actions to a doc. */
export type ReduceAll<S, A> = (
  state: S,
  actions: A[],
  encode?: Encode<S, A>,
) => ReduceAllResult<S, A>;

/**
 * Returns a plain-object snapshot of an Immer draft so the result is safe to embed in
 * an action stored on the undo stack. Returns non-draft inputs unchanged. The non-draft
 * passthrough exists because when a reducer applies multiple actions in one produce(),
 * an earlier action's wholesale assignment leaves the slot as a plain object, so the
 * next action would crash if it called `current` unconditionally.
 */
export const snapshotDraft = <T>(v: T): T => (isDraft(v) ? current(v as Draft<T>) : v);

// The slot that holds one part of a path in a node: a field of an object, or the index
// of the list entry with that key.
const slotOf = (node: record.Unknown, part: string): string | number =>
  Array.isArray(node) ? record.indexOfKey(node, part) : part;

// Parses value through schema. On a failure, each field of an object or list parses on
// its own, and a field that fails stays as it is: a form holds an invalid value in the
// cache until it passes.
const decode = (schema: z.ZodType, value: unknown): unknown => {
  const parsed = schema.safeParse(value);
  if (parsed.success) return parsed.data;
  if (!narrow.isPlainObject(value) && !Array.isArray(value)) return value;
  const decodeChild = (child: unknown, key: string | number) => {
    const childZ = zod.getFieldSchema(schema, String(key), {
      optional: true,
      values: value,
    });
    return childZ == null ? child : decode(childZ, child);
  };
  return Array.isArray(value) ? value.map(decodeChild) : record.map(value, decodeChild);
};

// Reports whether schema is an optional field that does not take null.
const isOptional = (schema: z.ZodType): boolean =>
  schema._zod.def.type === "optional" && !schema.safeParse(null).success;

// Decodes the value that a set or insert placed in the document through the schema at
// its path, so a value such as a TimeStamp holds its class. The decode runs after the
// apply, which copies the value and drops its classes. The Core sends a cleared field
// as a set of null, so a null in an optional field of an object removes the field.
const decodePlaced = (doc: record.Unknown, action: patch.Action, schema: z.ZodType) => {
  if (action.type !== "set" && action.type !== "insert") return;
  const path = patch.pathOf(action);
  const valueZ = zod.getFieldSchema(schema, path.join(deep.SEPARATOR), {
    optional: true,
    values: doc,
  });
  if (valueZ == null) return;
  const parent = path
    .slice(0, -1)
    .reduce((node, part) => node[slotOf(node, part)] as record.Unknown, doc);
  const slot = slotOf(parent, path[path.length - 1]);
  if (parent[slot] === null && !Array.isArray(parent) && isOptional(valueZ))
    delete parent[slot];
  else parent[slot] = decode(valueZ, parent[slot]);
};

const applyInverse = <S extends object>(
  state: Draft<S>,
  action: patch.Action,
  schema: z.ZodType,
): patch.Action[] => {
  const opts = { schema, data: state };
  const doc = state as record.Unknown;
  const camel = patch.snakeToCamel(action, opts);
  const inverse = patch.apply(doc, camel, { snapshot: snapshotDraft });
  if (inverse.length > 0) decodePlaced(doc, camel, schema);
  return inverse.map((a) => patch.camelToSnake(a, opts));
};

/**
 * Applies a path action to a draft of a cached document. The action holds the form the
 * Core stores, with snake_case keys, and the draft holds the camelCase form that the
 * client decodes. The result targets the path that the action changes, and holds the
 * inverse actions in the form the Core stores.
 * @param schema - The document's schema, which names the keys that keep their case and
 * decodes the value that the action places.
 * @throws {Error} if the document cannot hold the action.
 */
export const applyPath = <S extends object>(
  state: Draft<S>,
  action: patch.Action,
  schema: z.ZodType,
): HandlerResult<patch.Action> => {
  const inverse = applyInverse(state, action, schema);
  if (inverse.length === 0) return NO_OP_RESULT;
  return { inverse, targets: [patch.pathOf(action).join(".")] };
};

/**
 * Applies a path action to an entry of the map at root in a draft of a cached document,
 * such as one element config of a schematic. The result targets that entry.
 * @param root - The path of the map.
 * @param schema - The document's schema, which names the keys that keep their case and
 * decodes the value that the action places.
 * @throws {Error} if the action's path does not reach an entry of the map, or if the
 * document cannot hold the action.
 */
export const applyEntryPath = <S extends object>(
  state: Draft<S>,
  action: patch.Action,
  root: string[],
  schema: z.ZodType,
): HandlerResult<patch.Action> => {
  const path = patch.pathOf(action);
  if (path.length <= root.length || root.some((field, i) => path[i] !== field))
    throw new Error(`${path.join(".")} is not inside an entry of ${root.join(".")}`);
  const inverse = applyInverse(state, action, schema);
  if (inverse.length === 0) return NO_OP_RESULT;
  return { inverse, targets: [path[root.length]] };
};

/**
 * Applies a path action to a draft of a cached record whose path actions edit only the
 * top-level fields of a document, then parses the field that the action changes. The
 * action holds the snake_case form that the Core stores. A field that parses to
 * undefined is removed.
 * @param document - The schema of the fields that path actions edit, which also names
 * the keys that keep their case. It checks their shape only, since the Core validates
 * them.
 * @throws {Error} if the path does not start at a field of the document, or if the
 * field does not parse after the action.
 */
export const applyField = <S extends object>(
  state: Draft<S>,
  action: patch.Action,
  document: z.ZodObject,
): HandlerResult<patch.Action> => {
  const path = patch.pathOf(action);
  const [field] = caseconv.snakeToCamelPath(path.slice(0, 1), {
    schema: document,
  }).path;
  const fieldZ: z.ZodType | undefined =
    field == null || !Object.hasOwn(document.shape, field)
      ? undefined
      : document.shape[field];
  if (fieldZ == null) throw new Error(`no editable field at "${path.join(".")}"`);
  const result = applyPath(state, action, document);
  if (result.inverse.length === 0) return result;
  const draft = state as record.Unknown;
  const value = snapshotDraft(draft[field]);
  const next: unknown = zod.parse(fieldZ, value, { label: field });
  if (next === undefined) delete draft[field];
  // The parse copies the field but shares its frozen values, so writing back an equal
  // copy would leave a later action in the batch unable to edit them.
  else if (!deep.equal(next, value)) draft[field] = next;
  return result;
};

/**
 * Replaces a draft of a cached record with the record that a create carries. A create
 * has no inverse.
 */
export const replace = <S extends record.Keyed<record.Key>>(
  state: Draft<S>,
  created: S,
): HandlerResult<never> => {
  const draft = state as record.Unknown;
  for (const key of Object.keys(draft)) if (!(key in created)) delete draft[key];
  Object.assign(draft, created);
  return { inverse: [], targets: [String(created.key)] };
};

const PATH_TYPES: ReadonlySet<string> = new Set(["set", "remove", "insert", "move"]);

/** @returns whether the action sets, removes, inserts, or moves a value at a path. */
export const isPathAction = (action: unknown): action is patch.Action =>
  narrow.isObject(action) && PATH_TYPES.has(String(action.type));

/**
 * Drops each action that the next one on the same part of the doc replaces, so the list
 * does the same to a doc with fewer actions.
 * @param partOf - Names the part of the doc that an action changes. An action with no
 * part stays.
 * @param replaces - Whether next leaves nothing of what action does to their part.
 */
export const compact = <A>(
  actions: A[],
  partOf: (action: A) => string | undefined,
  replaces: (next: A, action: A) => boolean,
): A[] => {
  const nextOn = new Map<string, A>();
  const kept: A[] = [];
  for (const action of actions.toReversed()) {
    const part = partOf(action);
    if (part != null) {
      const next = nextOn.get(part);
      if (next != null && replaces(next, action)) continue;
      nextOn.set(part, action);
    }
    kept.push(action);
  }
  return kept.reverse();
};

/**
 * @returns whether the action is a path action that changes one of the top-level
 * fields, named by wire name.
 */
export const changesField = (action: { type: string }, fields: readonly string[]) =>
  isPathAction(action) && fields.includes(patch.pathOf(action)[0]);

/**
 * Lists a set of each field that differs between base and next. Each set holds the
 * whole field, with its path and value in the snake_case form that the Core stores.
 * @param schema - The schema of base and next, which names the keys that keep their
 * case.
 * @param base - The stored values, or undefined to set each field that next holds.
 */
export const diffFields = <F extends string>(
  schema: z.ZodType,
  base: Partial<Record<F, unknown>> | undefined,
  next: Partial<Record<F, unknown>>,
  fields: F[],
): Array<{ type: "set"; set: patch.Set }> =>
  fields.flatMap((field) => {
    if (deep.equal(base?.[field], next[field])) return [];
    const { path, convert } = caseconv.camelToSnakePath([field], { schema });
    return [{ type: "set", set: { path, value: convert(next[field]), guards: [] } }];
  });

/**
 * createPathHandlers builds the set, remove, insert, and move handlers of a document's
 * action union from one function that applies a path action.
 */
export const createPathHandlers = <D, A>(
  apply: (state: D, action: patch.Action) => HandlerResult<A>,
) => ({
  set: (state: D, set: patch.Set) => apply(state, { type: "set", set }),
  remove: (state: D, remove: patch.Remove) => apply(state, { type: "remove", remove }),
  insert: (state: D, insert: patch.Insert) => apply(state, { type: "insert", insert }),
  move: (state: D, move: patch.Move) => apply(state, { type: "move", move }),
});

/**
 * createFieldHandlers builds the path handlers of a document whose top-level fields are
 * each editable. Each action passes through {@link applyField} with the document.
 */
export const createFieldHandlers = (document: z.ZodObject) =>
  createPathHandlers((state: object, action: patch.Action) =>
    applyField(state, action, document),
  );

// Returns a copy of the plain objects and arrays in value. Other objects, such as a
// TimeStamp, are shared.
const copyPlain = <T>(value: T): T => {
  if (typeof value !== "object" || value === null) return value;
  if (!Array.isArray(value) && !narrow.isPlainObject(value)) return value;
  if (Array.isArray(value)) return value.map((child) => copyPlain(child)) as T;
  // The spread makes each field, "__proto__" too, so the writes below only replace.
  const out: Record<string, unknown> = { ...value };
  for (const key in out) {
    const child = out[key];
    if (typeof child === "object" && child !== null) out[key] = copyPlain(child);
  }
  return out as T;
};

/**
 * createReduceAll lifts a per-variant `reduceOne` switch into a batched
 * reducer. The returned function applies each action against an Immer draft of
 * `state` in order, accumulates the inverses in reverse application order so a
 * single undo replays them correctly, and unions the targets and the touches. The
 * caller's actions stay unchanged. Given an encode, the reducer applies what it returns
 * for each action and the doc that the actions before it make.
 */
export const createReduceAll =
  <S, A>(
    reduceOne: (draft: Draft<S>, action: A) => HandlerResult<A>,
  ): ReduceAll<S, A> =>
  (state, actions, encode = (_, action) => action) => {
    const inverses: A[][] = [];
    const targetsSet = new Set<string>();
    const touchesSet = new Set<string>();
    const next = produce(state, (draft) => {
      for (const action of actions) {
        // Immer does not draft an object that an action puts into the draft, so a later
        // action in the batch edits it in place. The copy keeps that edit off the
        // caller's action, which an earlier reduce can have frozen.
        const result = reduceOne(draft, copyPlain(encode(draft as S, action)));
        inverses.push(result.inverse);
        for (const t of result.targets) targetsSet.add(t);
        for (const t of result.touches ?? []) touchesSet.add(t);
      }
    });
    return {
      next,
      inverse: inverses.reverse().flat(),
      targets: Array.from(targetsSet),
      touches: Array.from(touchesSet),
    };
  };

/**
 * createEncodeAll lifts the encode of one action into the encode of a batch. A path
 * action encodes against the doc that the actions before it make. One reduce makes that
 * doc for the whole batch, so the cost does not grow with the square of its length.
 */
export const createEncodeAll =
  <S, A>(reduceAll: ReduceAll<S, A>, encode: Encode<S, A>) =>
  (state: S, actions: A[]): A[] => {
    const encoded: A[] = [];
    const last = actions.findLastIndex(isPathAction);
    let doc = state;
    if (last > 0)
      doc = reduceAll(state, actions.slice(0, last), (before, action) => {
        const result = encode(before, action);
        encoded.push(result);
        return result;
      }).next;
    const rest = actions.slice(encoded.length).map((action) => encode(doc, action));
    return [...encoded, ...rest];
  };

/**
 * scopedZ builds the schema for envelopes broadcast on the sy_<service>_set
 * cluster signals channel. The framer's JSON codec runs snakeToCamel before
 * handing the value to the schema, so `dispatchKey` and `seq` are camelCase
 * here even though the server emits them as snake_case. `seq` defaults to 0 so
 * frames from servers that predate the field stay parseable.
 */
export const scopedZ = <K extends z.ZodType, A extends z.ZodType>(
  keyZ: K,
  actionZ: A,
) =>
  z.object({
    key: keyZ,
    dispatchKey: z.string(),
    seq: z.number().int().nonnegative().default(0),
    actions: actionZ.array(),
  });

/**
 * dispatchReqZ builds the request body schema for the per-service dispatch
 * endpoint. Stays camelCase; the JSON codec runs camelToSnake on encode so the
 * wire ends up snake_case without per-field conversion here.
 */
export const dispatchReqZ = <K extends z.ZodType, A extends z.ZodType>(
  keyZ: K,
  actionZ: A,
) =>
  z.object({
    key: keyZ,
    dispatchKey: z.string(),
    actions: actionZ.array(),
  });

/** The payload of a dispatch entry in a batch. */
export interface DispatchPayload<K, A> {
  key: K;
  /** Set when the controller of the document holds the entry as pending. */
  dispatchKey?: string;
  actions: A[];
}

/**
 * dispatchResZ builds the response body schema for the per-service dispatch endpoint:
 * the actions the Core added after the dispatched ones, such as a set of a field that
 * only the Core computes. A service that adds none sends an empty body.
 */
export const dispatchResZ = <A extends z.ZodType>(actionZ: A) =>
  z.object({ actions: actionZ.array().default([]) });

// Zod compiles a schema in its first parse. One option of the union compiles much
// faster than the whole union.
const optionOf = <A extends { type: string }>(
  actionZ: z.ZodType<A>,
  type: A["type"],
): z.ZodType => {
  if (!(actionZ instanceof z.ZodDiscriminatedUnion)) return actionZ;
  const options: readonly z.core.$ZodType[] = actionZ.options;
  const option = options.find((o) => o._zod.propValues?.type?.has(type));
  return option instanceof z.ZodType ? option : actionZ;
};

/**
 * createBuilder returns a function that makes the builder of one type of action. The
 * builder parses an action that holds its payload in field with actionZ, so it throws
 * a zod.ParseError that names label and the action type for a bad payload.
 */
export const createBuilder =
  <A extends { type: string }>(label: string, actionZ: z.ZodType<A>) =>
  <T extends A["type"]>(
    type: T,
    field: Exclude<keyof Extract<A, { type: T }>, "type">,
  ) => {
    let schema: z.ZodType | undefined;
    return (payload: unknown): A => {
      schema ??= optionOf(actionZ, type);
      return zod.parse(
        schema,
        { type, [field]: payload },
        { label: `${label} ${type} action` },
      ) as A;
    };
  };
