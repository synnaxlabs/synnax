// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { alamos } from "@synnaxlabs/alamos";
import { NotFoundError, UnexpectedError, ValidationError } from "@synnaxlabs/client";
import { deep, errors, map, type record, shallow, state, zod } from "@synnaxlabs/x";
import * as z from "zod";

import { delta } from "@/aether/aether/delta";
import {
  Batcher,
  type MainInvokeRequest,
  type MainMessage,
  type MainUpdateRequest,
  type Sender,
  type WorkerComms,
  type WorkerMessage,
  wrapWorkerScope,
} from "@/aether/aether/message";

export {
  Batcher,
  createMockPair,
  type MainComms,
  type MainMessage,
  type WorkerComms,
  type WorkerMessage,
  wrapWorker,
  wrapWorkerScope,
} from "@/aether/aether/message";

const newTreeError = (e: unknown, pathOrMessage?: string): Error => {
  if (e instanceof Error) {
    e.message = `[${pathOrMessage}] - ${e.message}`;
    return e;
  }
  return new Error(`[${pathOrMessage ?? "unknown error"}] - ${String(e)}`, {
    cause: e,
  });
};

/** Factory passed to {@link Component._updateState} so a {@link Composite} can lazily
 * instantiate a missing child, wiring `parent` so the child can resolve inherited
 * context up the tree. */
interface CreateComponent {
  (parent: Node): Component;
}

export interface UpdateStateParams extends Pick<
  MainUpdateRequest,
  "path" | "type" | "state"
> {
  create: CreateComponent;
}

export interface InvokeMethodParams extends Omit<MainInvokeRequest, "variant"> {}

/** A node in the worker-side Aether tree, identified by `type` (class) and `key`
 * (instance). The `_`-prefixed methods are the internal tree protocol — implementations
 * live on {@link Leaf} and {@link Composite}; subclasses should not call them. */
export interface Component {
  type: string;
  key: string;
  toString(): string;
  _updateState: (params: UpdateStateParams) => void;
  _delete: (path: readonly string[]) => void;
  _invokeMethod: (params: InvokeMethodParams) => void;
}

/** Required constructor arguments for every Aether {@link Component}. */
export interface ComponentConstructorProps {
  /** Path from the root; its last element becomes the component's `key`. */
  path: readonly string[];
  type: string;
  /** Channel for posting messages back to the main thread. */
  sender: Sender;
  instrumentation: alamos.Instrumentation;
  /** The parent node, used to resolve inherited context up the tree. `null` only at the
   * tree root. */
  parent: Node | null;
}

/** Constructor signature every entry in a {@link ComponentRegistry} must satisfy. */
export interface ComponentConstructor {
  new (props: ComponentConstructorProps): Component;
}

declare const contextValue: unique symbol;

/** A key in the Aether context, typed by the value stored at it. Create one with
 * {@link createContextKey}. */
export type ContextKey<P> = string & { readonly [contextValue]: (value: P) => P };

/** Creates a {@link ContextKey} for values of type `P`. The provider and its readers
 * must use the same key. */
export const createContextKey = <P>(key: string): ContextKey<P> => key as ContextKey<P>;

/** Passed to {@link Leaf.afterUpdate} / {@link Leaf.afterDelete}: read inherited
 * parent-context values and publish new ones to descendants. */
export interface Context {
  /** Returns the parent-context value at `key`. Throws {@link NotFoundError} if the key
   * is absent. */
  get<P>(key: ContextKey<P>): P;
  /** Returns the parent-context value at `key`, or `null` if absent. */
  getOptional<P>(key: ContextKey<P>): P | null;
  /** Reports whether a parent-context value exists at `key`. Does not see values set on
   * this component via {@link Context.set}; use {@link Context.wasSetPreviously} for
   * that. */
  has(key: string): boolean;
  /** Publishes `value` at `key` to this component's descendants. The publishing
   * component itself does not see the value via {@link Context.get} — overriding a
   * parent's key keeps the parent's value visible locally. If `trigger` (default
   * `true`), descendants are notified of the change. */
  set<P>(key: ContextKey<P>, value: P, trigger?: boolean): void;
  /** Reports whether this component has previously published a value at `key`.
   * Counterpart to {@link Context.has}, which sees only parent values. */
  wasSetPreviously(key: string): boolean;
}

/** Schema describing the invocable methods of a component. Keys are method names;
 * values are the per-method `z.ZodFunction` describing inputs and output. */
export type MethodsSchema = Record<string, z.ZodFunction>;

/** Empty {@link MethodsSchema} for components that do not invoke any methods. */
export type EmptyMethodsSchema = Record<string, never>;

/** Worker-side handler signatures derived from a {@link MethodsSchema}. A schema with a
 * sync output may be implemented sync or async; a schema with a `Promise<T>` output
 * must be implemented async (no double-wrap). */
export type HandlersFromSchema<T> = {
  [K in keyof T]: T[K] extends z.ZodType<infer F>
    ? F extends (...params: infer A) => infer R
      ? [R] extends [Promise<unknown>]
        ? (...params: A) => R
        : (...params: A) => R | Promise<R>
      : never
    : never;
};

/** Reports whether `schema` describes a fire-and-forget method (output is
 * `void`/`never`/`unknown` — i.e. no response is required). */
export const isFireAndForget = <F extends z.ZodFunction>(schema: F): boolean => {
  const outputType = schema._zod.def.output;
  return (
    outputType instanceof z.ZodVoid ||
    outputType instanceof z.ZodNever ||
    outputType instanceof z.ZodUnknown
  );
};

/** Main-side caller signatures derived from a {@link MethodsSchema}. Void outputs
 * become fire-and-forget; non-void outputs return `Promise<R>`. */
export type CallersFromSchema<T> = {
  [K in keyof T]: T[K] extends z.ZodType<infer F>
    ? F extends (...params: infer A) => infer R
      ? R extends void
        ? (...params: A) => void
        : (...params: A) => Promise<Awaited<R>>
      : never
    : never;
};

/**
 * Base class for every node in the worker-side Aether tree. {@link Node} owns tree
 * membership (parent, depth, deletion) and the context-propagation machinery: a node
 * publishes context values to its descendants via {@link Context.set} and subscribes to
 * values published by its ancestors via {@link Context.get}. {@link Leaf} layers typed
 * state and invocable methods on top; {@link Composite} adds a children registry. The
 * context internals are members of this shared base so a node can reach its parent's
 * and subscribers' state directly. A childless node (a pure {@link Leaf}) never gains
 * descendants, so its provider-side {@link ctxSubscribers} stays empty; only nodes that
 * own children ({@link Composite}s) ever accumulate subscribers.
 */
export abstract class Node implements Component {
  readonly type: string;
  /** Path from the root; this node's identity. Its last element is {@link key}. */
  protected readonly path: readonly string[];
  /** Channel for posting messages back to the main thread. */
  protected readonly sender: Sender;
  readonly instrumentation: alamos.Instrumentation;
  private _deleted: boolean = false;
  /** The parent node, used to resolve inherited context. `null` only at the root. */
  private _parent: Node | null;
  /** Distance from the root (root is 0), derived from the parent chain at construction.
   * Providers are always strict ancestors of their subscribers, so depth is a valid
   * topological order for context propagation. */
  private readonly _depth: number;
  /** Context values this node has published to its descendants. A node is the provider
   * of every key in this map for the descendants nearest to it. */
  protected readonly childCtxValues: Map<string, unknown>;
  /** Keys in {@link childCtxValues} this node changed during the current
   * {@link afterUpdate}. Drives selective propagation; cleared at the start of each
   * run. */
  private readonly childCtxChangedKeys: Set<string>;
  /** Provider side: for each key this node publishes, the descendants currently
   * subscribed to it (i.e. those that resolved this node as their nearest provider of
   * that key on their last {@link afterUpdate}). Empty for a childless {@link Leaf}. */
  private readonly ctxSubscribers = new Map<string, Set<Node>>();
  /** Consumer side: keys this node read on its last {@link afterUpdate}, mapped to the
   * provider it resolved each to. Diffed every run to keep subscriptions current. */
  private readonly ctxSubscriptions = new Map<string, Node>();
  /** Accumulator for the in-progress {@link afterUpdate}: keys read so far mapped to
   * their resolved provider (or `null` if unresolved). Non-`null` only while
   * {@link afterUpdate} is running, so reads outside that window are not tracked. */
  private ctxReads: Map<string, Node | null> | null = null;
  /** {@link toString} and the span labels derived from it, built once. `type` and
   * `path` never change, and every update would otherwise rebuild these strings only
   * for noop instrumentation to discard them. */
  private readonly label: string;
  private readonly afterUpdateSpan: string;
  protected readonly updateStateSpan: string;
  private readonly deleteSpan: string;
  /** Built on first use and reused. The object closes over `this` alone, so a fresh one
   * per {@link afterUpdate} would be six identical allocations per update. */
  private cachedCtx: Context | null = null;

  constructor({
    path,
    type,
    sender,
    instrumentation,
    parent,
  }: ComponentConstructorProps) {
    this.type = type;
    this.path = path;
    this.label = `${type}(${path.at(-1)})`;
    this.afterUpdateSpan = `${this.label}:afterUpdate`;
    this.updateStateSpan = `${this.label}:updateState`;
    this.deleteSpan = `${this.label}:delete`;
    this.sender = sender;
    this.instrumentation = instrumentation.child(this.label);
    this._parent = parent;
    this._depth = this._parent == null ? 0 : this._parent._depth + 1;
    this.childCtxValues = new Map();
    this.childCtxChangedKeys = new Set();
  }

  /** Local name: the last element of the path, unique only among siblings. */
  get key(): string {
    return this.path[this.path.length - 1];
  }

  /** True once the node has been spliced out of the tree. Stays true for the remainder
   * of the instance's lifetime. */
  get deleted(): boolean {
    return this._deleted;
  }

  toString(): string {
    return this.label;
  }

  private get ctx(): Context {
    return (this.cachedCtx ??= {
      get: <P>(key: ContextKey<P>): P => {
        const provider = this.readCtx(key);
        if (provider == null)
          throw new NotFoundError(
            `Context value for ${key} not found on ${this.toString()}`,
          );
        return provider.childCtxValues.get(key) as P;
      },
      getOptional: <P>(key: ContextKey<P>): P | null => {
        const provider = this.readCtx(key);
        return provider == null ? null : (provider.childCtxValues.get(key) as P);
      },
      has: (key: string) => this.readCtx(key) != null,
      wasSetPreviously: (key: string) => this.childCtxValues.has(key),
      set: <P>(key: ContextKey<P>, value: P, trigger: boolean = true) => {
        this.childCtxValues.set(key, value);
        if (trigger) this.childCtxChangedKeys.add(key);
      },
    });
  }

  /** Resolves `key` to the nearest ancestor publishing it (self excluded) and records
   * the read against the in-progress {@link afterUpdate} so a subscription is formed.
   * Returns the provider, or `null` if unresolved. Self is excluded so a node
   * overriding a parent's key still reads the parent's value via {@link Context.get}.
   * The read is not recorded outside an {@link afterUpdate} (e.g. during
   * {@link afterDelete}), where {@link ctxReads} is `null`. */
  private readCtx(key: string): Node | null {
    let node = this._parent;
    while (node != null && !node.childCtxValues.has(key)) node = node._parent;
    this.ctxReads?.set(key, node);
    return node;
  }

  /** Runs {@link afterUpdate} with context-read tracking active, then reconciles the
   * resulting subscriptions. Used for both state-driven updates and context-driven
   * re-runs. */
  protected runAfterUpdate(): void {
    const endSpan = this.instrumentation.T.debug(this.afterUpdateSpan);
    const prevReads = this.ctxReads;
    this.ctxReads = new Map();
    this.childCtxChangedKeys.clear();
    try {
      this.afterUpdate(this.ctx);
    } finally {
      this.reconcileSubscriptions(this.ctxReads);
      this.ctxReads = prevReads;
      endSpan();
    }
  }

  /** Diffs the keys read this pass against the prior subscriptions, updating both this
   * node's {@link ctxSubscriptions} and each provider's {@link ctxSubscribers}. Re-runs
   * every pass so conditional reads subscribe/unsubscribe as they appear and disappear.
   */
  private reconcileSubscriptions(reads: Map<string, Node | null>): void {
    for (const [key, oldProvider] of this.ctxSubscriptions) {
      const stillReading = reads.has(key);
      if (stillReading && reads.get(key) === oldProvider) continue;
      oldProvider.ctxSubscribers.get(key)?.delete(this);
      this.ctxSubscriptions.delete(key);
    }
    for (const [key, provider] of reads) {
      if (provider == null || this.ctxSubscriptions.get(key) === provider) continue;
      this.ctxSubscriptions.set(key, provider);
      map.getOrInsert(provider.ctxSubscribers, key, () => new Set()).add(this);
    }
  }

  /** Re-runs {@link afterUpdate} on every node subscribed to a key this node just
   * changed, cascading through their own changed keys. Subscribers run shallowest first
   * and at most once: since every provider is a strict ancestor of its subscribers,
   * depth order guarantees each node runs after all of its changed providers have
   * settled. */
  protected propagate(): void {
    if (this.childCtxChangedKeys.size === 0) return;
    const queued = new Set<Node>();
    const buckets = new Map<number, Node[]>();
    let minDepth = Infinity;
    let maxDepth = -Infinity;
    const enqueue = (provider: Node, keys: Iterable<string>): void => {
      for (const key of keys) {
        const subs = provider.ctxSubscribers.get(key);
        if (subs == null) continue;
        for (const sub of subs) {
          if (sub._deleted || queued.has(sub)) continue;
          queued.add(sub);
          const depth = sub._depth;
          map.getOrInsert(buckets, depth, () => []).push(sub);
          if (depth < minDepth) minDepth = depth;
          if (depth > maxDepth) maxDepth = depth;
        }
      }
    };
    enqueue(this, this.childCtxChangedKeys);
    for (let depth = minDepth; depth <= maxDepth; depth++) {
      const bucket = buckets.get(depth);
      if (bucket == null) continue;
      for (const node of bucket) {
        if (node._deleted) continue;
        try {
          node.runAfterUpdate();
        } catch (e) {
          throw newTreeError(e, `${node.toString()}.updateContext`);
        }
        if (node.childCtxChangedKeys.size > 0) enqueue(node, node.childCtxChangedKeys);
      }
    }
  }

  /** Internal: routes delete from the tree. Subclasses other than {@link Composite}
   * must not call this. */
  _delete(path: readonly string[]): void {
    try {
      const endSpan = this.instrumentation.T.debug(this.deleteSpan);
      this.validatePath(path);
      this._deleted = true;
      this.afterDelete(this.ctx);
      this.unsubscribeAll();
      endSpan();
    } catch (e) {
      throw newTreeError(e, `[${this.toString()}:delete]`);
    }
  }

  /** Removes this node from every provider's subscriber set and drops its own. For a
   * {@link Composite}, the child-first delete recursion has already torn down (and
   * unsubscribed) descendants before this runs. */
  protected unsubscribeAll(): void {
    for (const [key, provider] of this.ctxSubscriptions)
      provider.ctxSubscribers.get(key)?.delete(this);
    this.ctxSubscriptions.clear();
    this.ctxSubscribers.clear();
  }

  /** Hook fired after the node's state, context, or both are updated. Override to react
   * to changes. {@link Leaf.state}, {@link Leaf.prevState}, {@link Leaf.internal}, and
   * the provided {@link Context} are all available. */
  afterUpdate(_: Context): void {}

  /** Hook fired after the node is spliced out of the tree. Override for cleanup
   * (unsubscriptions, resource release, etc.). {@link deleted} is `true` here;
   * {@link Leaf.state} and {@link Leaf.prevState} are still readable. */
  afterDelete(_: Context): void {}

  protected validatePath(path: readonly string[]): void {
    if (path.length === 0)
      throw new UnexpectedError(
        `[aether.leaf.setState] ${this.toString()} received an empty path`,
      );
    const key = path[path.length - 1];
    if (path.length > 1)
      throw new UnexpectedError(
        `[aether.leaf.setState] - ${this.toString()} received a subPath ${path.join(
          ".",
        )} but is a leaf`,
      );
    if (key !== this.key)
      throw new UnexpectedError(
        `[aether.leaf.setState] - ${this.toString()} received a key ${key} but expected ${this.key}`,
      );
  }

  /** Internal: routes state updates from the tree. Subclasses other than
   * {@link Composite} must not call this. */
  abstract _updateState(params: UpdateStateParams): void;

  /** Internal: dispatches a method invocation addressed at this node. */
  abstract _invokeMethod(params: InvokeMethodParams): void;
}

/**
 * Base class for childless Aether components. The corresponding React component must
 * not have descendants that use Aether — use {@link Composite} for those. Subclasses
 * define a Zod {@link schema} for their state and override {@link afterUpdate} / {@link
 * afterDelete} for lifecycle behavior. To expose invocable methods, set {@link methods}
 * to a {@link MethodsSchema} and `implements HandlersFromSchema<typeof schema>` —
 * method names on the class must match keys in the schema.
 *
 * @example
 * ```typescript
 * const buttonMethodsZ = {
 *   onMouseDown: z.function({ input: z.tuple([]), output: z.void() }),
 *   onMouseUp: z.function({ input: z.tuple([]), output: z.number() }),
 * };
 *
 * class Button extends Leaf<typeof stateZ, {}, typeof buttonMethodsZ>
 *   implements HandlersFromSchema<typeof buttonMethodsZ> {
 *   override schema = stateZ;
 *   override methods = buttonMethodsZ;
 *   onMouseDown(): void { ... }
 *   onMouseUp(): number { return 42; }
 * }
 * ```
 */
export abstract class Leaf<
  StateSchema extends z.ZodType<record.Unknown>,
  InternalState extends {} = {},
  Methods extends MethodsSchema = EmptyMethodsSchema,
> extends Node {
  private readonly _internalState: InternalState;
  private _state: z.infer<StateSchema> | undefined;
  private _prevState: z.infer<StateSchema> | undefined;

  /** Zod schema for the component's state. Must be defined by every subclass. */
  schema: StateSchema | undefined = undefined;

  /** Optional schema enabling {@link Component._invokeMethod}. Each key must correspond
   * to a method on the class with a matching signature. */
  methods: Methods | undefined = undefined;
  private _methodImplementations: Record<
    string,
    (...args: unknown[]) => Promise<unknown>
  > | null = null;

  constructor(props: ComponentConstructorProps) {
    super(props);
    this._internalState = {} as InternalState;
  }

  private initializeMethods() {
    if (this.methods == null || this._methodImplementations != null) return;
    this._methodImplementations = {};
    for (const [name, schema] of Object.entries(this.methods)) {
      const methodFn = this[name as keyof this];
      if (typeof methodFn !== "function")
        throw new Error(`Method ${name} is not a function`);
      this._methodImplementations[name] = isFireAndForget(schema)
        ? schema.implement(methodFn.bind(this))
        : schema.implementAsync(methodFn.bind(this));
    }
  }

  private get _schema(): StateSchema {
    if (this.schema == null)
      throw new ValidationError(
        `[AetherLeaf] - expected subclass to define component schema, but none was found.
        Make sure to define a property 'schema' on the class.`,
      );
    return this.schema;
  }

  /** Sets the state on the worker side and sends the changed top-level fields to the
   * corresponding component on the main thread. Accepts either the next state value or
   * a pure function deriving it from the current state. Each top-level field must have
   * one writer, the main thread or the worker: a field both write can still swap
   * values when their updates cross in flight. */
  setState(next: state.SetArg<z.infer<StateSchema>>): void {
    const prev = this.state;
    const nextState = state.resolve(next, prev);
    this._prevState = shallow.copy(this._state);
    this._state = zod.parse(this._schema, nextState, { label: this.toString() });
    const changed = delta(prev, this._state);
    if (Object.keys(changed).length === 0) return;
    this.sender.send({ variant: "update", path: this.path, state: changed });
  }

  /** The component's current parsed state. Throws if read before the first update has
   * been applied. */
  get state(): z.infer<StateSchema> {
    if (this._state == null)
      throw new UnexpectedError(
        `[aether.leaf] state not defined in ${this.toString()}`,
      );
    return this._state;
  }

  /** Scratch space the component can use to hold derived or cached values that should
   * survive across updates without being part of the parsed state. */
  get internal(): InternalState {
    return this._internalState;
  }

  /** State prior to the most recent update. After the first update it equals
   * {@link state}. Throws when accessed before any update. */
  get prevState(): z.infer<StateSchema> {
    if (this._prevState === undefined) throw new Error("prevState not defined");
    return this._prevState;
  }

  /** Internal: routes state updates from the tree. Subclasses other than
   * {@link Composite} must not call this. */
  _updateState({ path, state }: UpdateStateParams): void {
    if (this.deleted) return;
    const first = this._state == null;
    try {
      this.initializeMethods();
      const endSpan = this.instrumentation.T.debug(this.updateStateSpan);
      this.validatePath(path);
      const merged = this._state == null ? state : { ...this._state, ...state };
      const state_ = zod.parse(this._schema, merged, { label: this.toString() });
      if (this._state != null)
        this.instrumentation.L.debug("updating state", () => ({
          diff: deep.difference(this.state as record.Unknown, state_ as record.Unknown),
        }));
      else this.instrumentation.L.debug("setting initial state", { state, path });
      this._prevState = this._state ?? state_;
      this._state = state_;
      this.runAfterUpdate();
      endSpan();
    } catch (e) {
      // A component whose first update fails never joins the tree.
      if (first) this.unsubscribeAll();
      throw newTreeError(e, `${this.toString()}.updateState`);
    }
  }

  protected handleInvokeError(
    { method, key, args }: InvokeMethodParams,
    error: unknown,
  ) {
    const expectsResponse = key != null;
    if (!expectsResponse)
      return console.error(
        `Error in fire and forget method ${method} on ${this.toString()}`,
        error,
      );

    const err = errors.fromUnknown(error);
    const wrapped = new Error(
      `Failed to execute ${method}(${key}) with args ${JSON.stringify(args)} on ${this.toString()}: ${err.message}`,
    );
    // Preserve the original error's name and stack across the worker boundary so the
    // main-thread receiver sees the inner type and frames rather than the wrapper's. We
    // do not also attach `err` as `cause` — the stack override already carries the
    // inner frames, so adding `cause` would just double-print them under V8.
    wrapped.name = err.name;
    wrapped.stack = err.stack;
    this.sender.send({
      variant: "invoke_response",
      key,
      result: undefined,
      error: errors.encode(wrapped),
    });
  }

  _invokeMethod(params: InvokeMethodParams): void {
    if (this.deleted) return;
    const { method, key, args } = params;
    const expectsResponse = key != null;
    const methodFn = this._methodImplementations?.[method];
    if (methodFn == null)
      return this.handleInvokeError(
        params,
        new Error(`Method ${method} not found on ${this.toString()}`),
      );
    // Dynamic dispatch - TypeScript can't track string → method lookup.
    try {
      const res = methodFn(...args);
      if (res instanceof Promise)
        res
          .then((r: unknown) => {
            if (expectsResponse)
              this.sender.send({ variant: "invoke_response", key, result: r });
          })
          .catch((e: unknown) => this.handleInvokeError(params, e));
    } catch (e) {
      this.handleInvokeError(params, e);
    }
  }
}

/**
 * Base class for Aether components that own children. Extends {@link Leaf} with a typed
 * children registry, descendant context propagation, and routing for
 * updates/deletes/invokes addressed at descendants. */
export abstract class Composite<
  StateSchema extends z.ZodType<record.Unknown>,
  InternalState extends {} = {},
  ChildComponents extends Component = Component,
  M extends MethodsSchema = EmptyMethodsSchema,
>
  extends Leaf<StateSchema, InternalState, M>
  implements Component
{
  private readonly _children: Map<string, ChildComponents> = new Map();

  /** Snapshot of the children, in insertion order. */
  get children(): readonly ChildComponents[] {
    return Array.from(this._children.values());
  }

  /** Returns the child at `key`, or `null` if none. The `T` cast is unchecked — callers
   * must know which subtype they are looking up. */
  getChild<T extends ChildComponents = ChildComponents>(key: string): T | null {
    return (this._children.get(key) ?? null) as T | null;
  }

  /** Returns the children whose `type` matches one of `types`. The `T` cast is
   * unchecked — callers must align the type filter with the asserted return type. */
  protected childrenOfType<T extends ChildComponents = ChildComponents>(
    ...types: Array<T["type"]>
  ): readonly T[] {
    return this.children.filter((c) =>
      types.includes(c.type),
    ) as unknown as readonly T[];
  }

  override _updateState(params: UpdateStateParams): void {
    const { path, type, create } = params;
    if (this.deleted) return;
    const subPath = this.parsePath(path);

    const isSelfUpdate = subPath.length === 0;
    if (isSelfUpdate) {
      super._updateState(params);
      this.propagate();
      return;
    }

    const childKey = subPath[0];
    const child = this.getChild(childKey);
    if (child != null) return child._updateState({ ...params, path: subPath });
    if (subPath.length > 1) {
      const childPath = path.slice(0, path.indexOf(childKey) + 1).join(".");
      const fullPath = path.join(".");
      throw new UnexpectedError(
        `Child of ${this.toString()} at path ${childPath} does not exist,
        but an extended path ${fullPath} was provided. This means that the aether
        tree is attempting to create a new child  of type ${type} (or nested children)
        on a child that does not exist.

        Children present: ${this.children.map((c) => `${c.type}:${c.key}`).join(".")}

        `,
      );
    }
    const newChild = create(this);
    newChild._updateState({ ...params, path: subPath });
    this._children.set(childKey, newChild as ChildComponents);
  }

  /** Deletes every child, running each full delete lifecycle. The component itself
   * stays alive, so the tree can be rebuilt by later updates. */
  clearChildren(): void {
    for (const c of this.children) c._delete([c.key]);
    this._children.clear();
  }

  override _delete(path: readonly string[]): void {
    const subPath = this.parsePath(path);
    if (subPath.length === 0) {
      this.clearChildren();
      super._delete([this.key]);
    }
    const child = this.getChild(subPath[0]);
    if (child == null) return;
    if (subPath.length > 1) return child._delete(subPath);
    this._children.delete(child.key);
    child._delete(subPath);
  }

  /** Walks down the tree by `path` (relative to this composite — i.e. excluding this
   * component's own key) and returns the component at the leaf, or `null` if any step
   * is missing. */
  findChildAtPath(path: string[]): Component | null {
    if (path.length === 0) return null;
    const [key, ...rest] = path;
    const child = this.getChild(key);
    if (child == null) return null;
    if (rest.length === 0) return child;
    if ("findChildAtPath" in child && typeof child.findChildAtPath === "function")
      return child.findChildAtPath(rest);

    return null;
  }

  private parsePath(path: readonly string[], type?: string): readonly string[] {
    const [key, ...subPath] = path;
    if (key == null)
      throw new Error(
        `Composite ${this.toString()} received an empty path${
          type != null ? ` for ${type}` : ""
        }`,
      );
    if (key !== this.key)
      throw new UnexpectedError(
        `[Composite.getRequiredKey] - ${this.toString()} received a key ${key} but expected ${this.key}`,
      );
    return subPath;
  }
}

/** Map from component `type` to constructor, consulted by {@link Root} to instantiate
 * new components on demand. */
export type ComponentRegistry = Record<string, ComponentConstructor>;

const aetherRootState = z.object({});

/** Arguments for {@link Root.render}. */
export interface RootProps {
  /** Map of component types this tree can instantiate. */
  registry: ComponentRegistry;
  /** Bidirectional channel with the main thread; usually {@link wrapWorkerScope} in
   * production or {@link createMockPair} in tests. */
  worker?: WorkerComms;
  /** Instrumentation used for logging, tracing, etc. */
  instrumentation?: alamos.Instrumentation;
}

const shouldNotCallCreate = () => {
  throw new Error("should not call create");
};

/** Top-level node of the worker-side Aether tree. Owns the {@link comms} channel and
 * the component {@link registry}; routes messages from the main thread to the
 * appropriate descendant. Construct via {@link Root.render}. */
export class Root extends Composite<typeof aetherRootState> {
  private static readonly TYPE = "root";
  private static readonly KEY = "root";

  private readonly comms: WorkerComms;
  private readonly registry: ComponentRegistry;

  override schema = aetherRootState;

  constructor({
    worker = wrapWorkerScope(),
    instrumentation = alamos.Instrumentation.NOOP,
    registry,
  }: RootProps) {
    // Every component in the tree shares this one sender, so a message batch spans the
    // whole tree rather than a single component.
    const sender = new Batcher<WorkerMessage>((values, transfer) =>
      worker.send(values, transfer),
    );
    super({
      path: [Root.KEY],
      type: Root.TYPE,
      sender,
      instrumentation,
      parent: null,
    });
    this.comms = worker;
    this.registry = registry;
  }

  /** Constructs a new Aether tree and starts handling messages on `comms`. Any
   * synchronous error thrown while processing a message is caught and surfaced on the
   * main thread as a {@link WorkerNotifyErrorRequest}. */
  static render(props: RootProps): Root {
    const root = new Root(props);
    root._updateState({
      path: [Root.KEY],
      type: "",
      state: {},
      create: shouldNotCallCreate,
    });
    // Messages are handled sequentially: concurrent component updates lead to races, so
    // the tree is implicitly serialized via the message queue. Each message is caught
    // on its own so one failure reports and the rest of the batch still applies.
    root.comms.handle((messages) => {
      for (const msg of messages)
        try {
          root.handle(msg);
        } catch (e) {
          root.sender.send({ variant: "error", error: errors.encode(e) });
        }
    });
    return root;
  }

  private handle(msg: MainMessage): void {
    const { variant } = msg;

    if (variant === "invoke_request") {
      this.invokeAtPath(msg);
      return;
    }

    if (variant === "delete") {
      this._delete(msg.path);
      return;
    }

    if (variant === "clear") {
      this.clearChildren();
      return;
    }

    const { path, type, state } = msg;
    this._updateState({
      path,
      type,
      state,
      create: (parent) => this.create({ path, type, parent }),
    });
  }

  private invokeAtPath(params: InvokeMethodParams): void {
    const { path } = params;
    const [rootKey, ...childPath] = path;
    if (rootKey !== Root.KEY) {
      this.handleInvokeError(
        params,
        new Error(`Invalid path: expected root key '${Root.KEY}', got '${rootKey}'`),
      );
      return;
    }

    if (childPath.length === 0) {
      this._invokeMethod(params);
      return;
    }

    const component = this.findChildAtPath(childPath);
    if (component == null) {
      this.handleInvokeError(
        params,
        new NotFoundError(`Component at path ${path.join(".")} not found`),
      );
      return;
    }

    component._invokeMethod(params);
  }

  private create({
    path,
    type,
    parent,
  }: Omit<ComponentConstructorProps, "sender" | "instrumentation">): Component {
    const Constructor = this.registry[type];
    if (Constructor == null)
      throw new UnexpectedError(`[Root.create] - ${type} not found in registry`);
    return new Constructor({
      path,
      type,
      sender: this.sender,
      instrumentation: this.instrumentation,
      parent,
    });
  }
}

/** Convenience binding of {@link Root.render}: constructs an Aether tree and binds it
 * to the provided `comms`. */
export const render = Root.render.bind(Root);
