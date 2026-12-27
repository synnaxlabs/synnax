// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import {
  useSyncedRef,
  useSyncExternalStoreWithSelector,
  useUniqueKey,
} from "@synnaxlabs/lyra/hooks";
import { type CrudeTimeSpan, deep, type destructor, record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { type Handle, type RawSetArg, Store } from "@/aether/store";

/** Value supplied by the Aether context to descendants of {@link Provider}. */
export interface ContextValue {
  /** Path of the nearest enclosing {@link Composite}, or `["root"]` at the top level.
   * Components append their key to derive their own path. */
  path: readonly string[];
  /** Store shared by every component below the {@link Provider}. */
  store: Store;
}

const DEFAULT_STORE = new Store({ workerEnabled: false });

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: { store: DEFAULT_STORE, path: ["root"] },
  displayName: "Aether.Context",
});

/** The contexts of this module that belong to one Core, for a bridge to a Core. */
export const CONTEXTS = [Context];

export interface ProviderProps extends PropsWithChildren {
  /** URL of the worker script to spawn. Ignored when {@link worker} is set. */
  workerURL?: string | URL;
  /** Opt out of spawning a worker. Aether mounts, but all worker-bound operations
   * no-op. */
  workerEnabled?: boolean;
  /** Pre-built comms (e.g. from {@link aether.createMockPair} in tests). Takes
   * precedence over {@link workerURL}. Ignored when {@link workerEnabled} is false. */
  worker?: aether.MainComms;
  /** Default timeout for async method invocations. Defaults to 5s. */
  invokeTimeout?: CrudeTimeSpan;
  /** Throws to the error boundary when main and the worker both change one top-level
   * field of a component's state. For specs; off by default. */
  strictWriters?: boolean;
}

const ROOT_PATH = ["root"] as const;

/** Roots an Aether tree: owns a {@link Store}, spawns or wraps the worker, and supplies
 * the context that descendant {@link use} / {@link useLifecycle} /
 * {@link Composite} calls read. Re-throws worker-reported errors so the nearest React
 * error boundary can catch them. */
export const Provider = ({ children, ...config }: ProviderProps): ReactElement => {
  const [store] = useState(() => new Store(config));
  const subscribeError = (listener: () => void) => {
    const unsubscribe = store.subscribeError(listener);
    return () => {
      unsubscribe();
      store.dispose();
    };
  };
  const getError = () => store.getError();
  const error = useSyncExternalStore(subscribeError, getError);
  if (error != null) throw error;

  // Spawn the worker on commit rather than in the Store constructor, which runs during
  // render. A tree with no Aether components still connects, so a worker that fails to
  // load reports it without waiting for a first component.
  useLayoutEffect(() => store.connect(), [store]);

  const value: ContextValue = { store, path: ROOT_PATH };

  return <Context value={value}>{children}</Context>;
};

/** Output of {@link useLifecycle}: the component's path, a typed setState, the methods
 * registry, and the subscribe / getSnapshot pair consumed by `useSyncExternalStore`. */
export interface UseLifecycleReturn<
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> {
  path: readonly string[];
  setState: (state: RawSetArg<StateSchema>, transfer?: Transferable[]) => void;
  methods: aether.CallersFromSchema<Methods>;
  subscribe: (listener: () => void) => destructor.Destructor;
  getSnapshot: () => z.infer<StateSchema>;
}

type StateHandler<T = unknown> = (state: T) => void;

interface UseLifecycleProps<
  StateSchema extends z.ZodType,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> {
  /** Component type, matched against the worker-side registry. */
  type: string;
  /** Zod schema validating both `initialState` and worker-pushed state. */
  schema: StateSchema;
  /** Key for the component, generated if omitted. Read on the mounting render only;
   * later changes are ignored. Remount under a React `key` to get a new identity. */
  aetherKey?: string;
  initialState: z.input<StateSchema>;
  /** Fired on worker-pushed state changes only (not on local setState). */
  onAetherChange?: StateHandler<z.infer<StateSchema>>;
  methods?: Methods;
  /** Timeout for this component's async methods. Defaults to the provider's timeout. */
  invokeTimeout?: CrudeTimeSpan;
}

/** Registers a component with the enclosing {@link Provider}'s {@link Store} and
 * returns the operations needed to drive it. Identity (store, enclosing path, and key)
 * is fixed on the mounting render; moving a component under a different
 * {@link Composite} needs a remount. Lower-level than {@link use}: it does
 * not subscribe React to state changes. Most callers want {@link use} or
 * {@link useUnidirectional} instead. */
export const useLifecycle = <
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
>({
  type,
  aetherKey,
  initialState,
  schema,
  onAetherChange,
  methods: methodsSchema,
  invokeTimeout,
}: UseLifecycleProps<StateSchema, Methods>): UseLifecycleReturn<
  StateSchema,
  Methods
> => {
  const key = useUniqueKey(aetherKey);
  const ctx = useContext();
  const onReceiveRef = useSyncedRef(onAetherChange);
  // Staging is pure: the store keeps only a weak reference and the worker hears nothing
  // until the attach below, so a render React discards drops its handle with its state.
  const [handle] = useState<Handle<StateSchema, Methods>>(() =>
    ctx.store.stage({
      type,
      path: [...ctx.path, key],
      schema,
      initialState,
      methodsSchema,
      invokeTimeout,
      onReceiveRef,
      parent: ctx.path,
    }),
  );

  // The handle outlives the effect so StrictMode's cleanup-then-setup remount, which
  // does not re-render, re-attaches this same component.
  useLayoutEffect(() => {
    handle.attach();
    return () => handle.detach();
  }, [handle]);

  // Every field is a closure the handle built once, so this runs on the mounting render
  // and never again. Wrapping them in `useCallback` would allocate an arrow and a
  // dependency array per render to reproduce identities that are already stable.
  return {
    path: handle.path,
    setState: handle.setState,
    methods: handle.methods,
    subscribe: handle.subscribe,
    getSnapshot: handle.getState,
  };
};

/** Mixin for React props of components that participate in the Aether tree. */
export interface ComponentProps {
  /** Optional override for the component's Aether key. Stable for the component's
   * lifetime; usually omitted to auto-generate. */
  aetherKey?: string;
}

export interface UseProps<
  StateSchema extends z.ZodType,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> extends Omit<UseLifecycleProps<StateSchema, Methods>, "onReceive"> {
  onAetherChange?: (state: z.infer<StateSchema>) => void;
}

interface ComponentContext {
  path: readonly string[];
}

/** Tuple returned by {@link use}: `[ctx, state, setState, methods]`. */
export type UseReturn<
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> = [
  ComponentContext,
  z.infer<StateSchema>,
  (state: RawSetArg<StateSchema>, transfer?: Transferable[]) => void,
  aether.CallersFromSchema<Methods>,
];

export interface UseUnidirectionalProps<
  StateSchema extends z.ZodType,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> extends Pick<
  UseLifecycleProps<StateSchema, Methods>,
  "schema" | "aetherKey" | "methods"
> {
  type: string;
  /** Source-of-truth state owned by the caller. Push-only: changes here propagate to
   * the worker, but worker pushes do not flow back. */
  state: z.input<StateSchema>;
}

export interface UseUnidirectionalReturn<
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> extends ComponentContext {
  methods: aether.CallersFromSchema<Methods>;
}

/** Calls push with the props, and those before them, after each render that changes
 * them, compared with `deep.equal`. The mounting render calls nothing: the create
 * message carries them. */
const usePush = <Props,>(
  props: Props,
  push: (props: Props, prev: Props) => void,
): void => {
  const sent = useRef(props);
  // In an effect rather than in render: a render React discards must not push state to
  // the worker. The store buffers to a microtask either way, so nothing lands later.
  useLayoutEffect(() => {
    const prev = sent.current;
    if (deep.equal(prev, props)) return;
    sent.current = props;
    push(props, prev);
  });
};

/** One-way binding for components whose state lives in React. Pushes `state` to the
 * worker on every change (compared with `deep.equal`); worker-side updates do not
 * propagate back. Use {@link use} for bidirectional state. */
export const useUnidirectional = <
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
>({
  state,
  ...rest
}: UseUnidirectionalProps<StateSchema, Methods>): UseUnidirectionalReturn<Methods> => {
  const { path, setState, methods } = useLifecycle<StateSchema, Methods>({
    ...rest,
    initialState: state,
  });
  usePush(state, (next) => setState(next));
  return { path, methods };
};

export interface UseControlledProps<
  StateSchema extends z.ZodType,
  Reported,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> extends Pick<
  UseLifecycleProps<StateSchema, Methods>,
  "type" | "schema" | "aetherKey" | "methods"
> {
  /** The fields of the state that the caller owns. One that a later render leaves out
   * goes back to its default. */
  props: z.input<StateSchema>;
  /** Picks what the worker reports from the state. */
  select: (state: z.infer<StateSchema>) => Reported;
}

export interface UseControlledReturn<
  Reported,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
> extends UseUnidirectionalReturn<Methods> {
  reported: Reported;
}

/** Binding for components whose caller owns some fields of the state, and whose worker
 * reports the others. Pushes `props` on every change, and renders again only when what
 * `select` picks changes, both compared with `deep.equal`. */
export const useControlled = <
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Reported,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
>({
  props,
  select,
  ...rest
}: UseControlledProps<StateSchema, Reported, Methods>): UseControlledReturn<
  Reported,
  Methods
> => {
  const { path, setState, methods, subscribe, getSnapshot } = useLifecycle<
    StateSchema,
    Methods
  >({ ...rest, initialState: props });
  usePush(props, (next, prev) => {
    const cleared = record.map(prev, () => undefined);
    setState((state) => ({ ...state, ...cleared, ...next }));
  });
  const reported = useSyncExternalStoreWithSelector(
    subscribe,
    getSnapshot,
    select,
    deep.equal,
  );
  return { path, methods, reported };
};

/** Bidirectional binding: registers the component, subscribes React to its state via
 * `useSyncExternalStore`, and returns the current state, a setter, and the methods
 * registry. */
export const use = <
  StateSchema extends z.ZodType<record.Unknown, record.Unknown>,
  Methods extends aether.MethodsSchema = aether.EmptyMethodsSchema,
>(
  props: UseProps<StateSchema, Methods>,
): UseReturn<StateSchema, Methods> => {
  const { path, setState, methods, subscribe, getSnapshot } = useLifecycle<
    StateSchema,
    Methods
  >(props);
  const state = useSyncExternalStore(subscribe, getSnapshot);
  return [{ path }, state, setState, methods];
};

export interface CompositeProps extends PropsWithChildren {
  path: readonly string[];
}

/** Pushes a new Aether path into the context so descendants register as children of the
 * composite component identified by `path`. */
export const Composite = ({ children, path }: CompositeProps): ReactElement => {
  const ctx = useContext();
  const value: ContextValue = { ...ctx, path };
  return <Context value={value}>{children}</Context>;
};
Composite.displayName = "Aether.Composite";
